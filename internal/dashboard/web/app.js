(() => {
  const params = new URLSearchParams(window.location.search);
  const IS_POPOVER = params.get("popover") === "1";
  const TOKEN = params.get("token") || "";
  if (TOKEN && !IS_POPOVER) {
    try { window.history.replaceState({}, document.title, "/"); } catch (_) {}
  }

  const TAB_META = {
    overview: ["Overview", "Is your Mac ready to be wiped? Start here."],
    backups: ["Backups & Restore", "Create an encrypted backup, restore a whole Mac, or pick individual files and apps."],
    bloat: ["Disk Space & Loose Files", "Find what is eating disk space and personal files that are not backed up anywhere else."],
    git: ["Git Repositories", "Uncommitted changes, stashes, and unpushed commits you would lose in a wipe."],
    drives: ["External Drives", "Plug in a registered drive and backups sync to it automatically."],
    cloud: ["Cloud & Schedule", "Configure S3/R2/B2 auto-backup with Keychain credentials and battery-aware scheduling."],
    key: ["Recovery Key", "Protect your backup key with a passphrase, or print a QR recovery card."],
    finish: ["After Restore", "Re-grant macOS permissions your apps need, one pane at a time."],
    settings: ["Settings", "Launch at login, CLI symlink, and minimal macOS helper bootstrap."],
    logs: ["Logs", "Diagnostic logs with secrets removed, safe to attach to a bug report."]
  };

  let currentTab = "overview";
  let secretQRVisible = false;
  let activeLogContent = "";
  let activeEventSource = null;

  // Client-side cache so switching tabs renders in 0ms without re-running commands!
  const tabLoadedAt = {};
  const TAB_CLIENT_TTL_MS = 30000;

  const $ = (id) => document.getElementById(id);

  // Theme switcher (Light default / Auto / Dark / Dusk) persisted in localStorage
  function applyTheme(mode) {
    const valid = ["light", "auto", "dark", "dusk"].includes(mode) ? mode : "light";
    document.documentElement.dataset.theme = valid;
    try { localStorage.setItem("stash_theme", valid); } catch (_) {}
    document.querySelectorAll("#theme-switcher .theme-btn").forEach((b) => {
      b.classList.toggle("active", b.dataset.themeChoice === valid);
    });
  }
  const savedTheme = (() => { try { return localStorage.getItem("stash_theme") || "light"; } catch (_) { return "light"; } })();
  applyTheme(savedTheme);
  document.querySelectorAll("#theme-switcher .theme-btn").forEach((b) => {
    b.addEventListener("click", () => applyTheme(b.dataset.themeChoice));
  });

  function fmtBytes(b) {
    if (!b || b <= 0) return "0 B";
    const units = ["B", "KB", "MB", "GB", "TB"];
    let i = 0, v = Number(b);
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return (v >= 100 || i === 0 ? v.toFixed(0) : v.toFixed(1)) + " " + units[i];
  }

  function esc(s) {
    return String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;" }[c]));
  }

  function toast(msg, kind = "ok") {
    const el = document.createElement("div");
    el.className = "toast " + kind;
    el.textContent = msg;
    $("toast-container").appendChild(el);
    setTimeout(() => el.remove(), 4200);
  }

  function updateCachePill(cachedAtHeader, refreshingHeader) {
    const pill = $("cache-status-pill");
    if (!pill) return;
    if (refreshingHeader === "true") {
      pill.textContent = "Syncing in bg...";
      pill.className = "pill info";
    } else if (cachedAtHeader) {
      pill.textContent = "Cached";
      pill.className = "pill ok";
    }
  }

  async function api(path, opts = {}) {
    const headers = Object.assign({ "X-Stash-Token": TOKEN }, opts.headers || {});
    if (opts.body && typeof opts.body === "object") {
      headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(opts.body);
    }
    const res = await fetch(path, Object.assign({}, opts, { headers }));
    updateCachePill(res.headers.get("X-Stash-Cached-At"), res.headers.get("X-Stash-Refreshing"));
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  function withRefresh(path, force) {
    if (!force) return path;
    return path + (path.includes("?") ? "&" : "?") + "refresh=1";
  }

  // Navigation (instant from DOM/client cache; background revalidates silently if older than TTL)
  function switchTab(tab) {
    if (!TAB_META[tab]) return;
    currentTab = tab;
    document.querySelectorAll(".nav-item").forEach((b) => b.classList.toggle("active", b.dataset.tab === tab));
    document.querySelectorAll(".tab-panel").forEach((p) => p.classList.toggle("active", p.id === "tab-" + tab));
    $("page-title").textContent = TAB_META[tab][0];
    $("page-subtitle").textContent = TAB_META[tab][1];

    const last = tabLoadedAt[tab] || 0;
    if (!last) {
      loadTab(tab, false);
    } else if (Date.now() - last > TAB_CLIENT_TTL_MS) {
      // Silent background refresh without wiping existing DOM!
      loadTab(tab, false, true);
    }
  }

  document.querySelectorAll(".nav-item").forEach((btn) => {
    btn.addEventListener("click", () => switchTab(btn.dataset.tab));
  });
  document.querySelectorAll("[data-jump]").forEach((el) => {
    el.addEventListener("click", () => switchTab(el.dataset.jump));
  });

  function invalidateClientCache(...tabs) {
    if (tabs.length === 0) {
      Object.keys(tabLoadedAt).forEach((k) => delete tabLoadedAt[k]);
      return;
    }
    tabs.forEach((t) => delete tabLoadedAt[t]);
  }

  // Expose hooks for native Stash.app macOS Menu Bar / NSPopover actions
  window.stashNavigate = (tab) => switchTab(tab);
  window.stashRunQuickAction = (action) => {
    if (action === "autopilot") runAutopilot();
    else if (action === "backup") runJob({ action: "backup", vault_wip: true });
    else if (action === "cloud-sync") runJob({ action: "cloud-sync" }, () => loadCloudAndSchedule(true));
    else if (action === "drive-sync") runJob({ action: "drive-sync", verify: true }, () => loadDrives(true));
    else if (action === "clean-caches") {
      switchTab("bloat");
      setTimeout(() => $("btn-clean-safe-caches")?.click(), 200);
    }
  };

  async function runAutopilot() {
    setDrawerOpen(true);
    $("terminal-output").textContent = "";
    $("job-status-dot").className = "status-dot running";
    $("job-title").textContent = "Make Mac Wipe-Safe Autopilot";
    $("job-subtitle").textContent = "Running end-to-end protection...";
    try {
      const r = await api("/api/autopilot/run", { method: "POST" });
      streamJobByID(r.job_id, r.title, () => {
        loadOverview(true);
        loadDrift(true);
      });
    } catch (err) {
      $("job-status-dot").className = "status-dot err";
      $("job-subtitle").textContent = err.message;
      toast("Autopilot error: " + err.message, "err");
    }
  }

  async function loadDrift(force = false) {
    const el = $("drift-metrics");
    if (!el) return;
    try {
      const d = await api(withRefresh("/api/drift", force));
      if (!d.has_backup) {
        el.innerHTML = `<span class="drift-metric">No backup yet — create your first encrypted snapshot to start tracking drift.</span>`;
        return;
      }
      const items = [
        `<span class="drift-metric">Last backup <strong>${esc(d.last_backup_age)}</strong></span>`,
        `<span class="drift-metric"><strong>${d.modified_dotfiles || 0}</strong> edited dotfiles</span>`,
        `<span class="drift-metric"><strong>${d.dirty_repos || 0}</strong> dirty repos</span>`,
        `<span class="drift-metric"><strong>${d.unpushed_repos || 0}</strong> unpushed repos</span>`,
        `<span class="drift-metric"><strong>${d.brew_formulae || 0}</strong> brews / <strong>${d.brew_casks || 0}</strong> casks</span>`
      ];
      el.innerHTML = items.join("");
    } catch (_) {}
  }

  async function checkUpdates() {
    try {
      const u = await api("/api/system/update-check");
      const pill = $("update-pill");
      if (pill && u.update_available && u.release_url) {
        pill.textContent = `Update v${u.latest_version}`;
        pill.href = u.release_url;
        pill.hidden = false;
      }
    } catch (_) {}
  }

  // Background prefetcher: warms all other tabs right after initial paint so first click on ANY tab is 0ms!
  function prefetchAllTabsInBackground() {
    setTimeout(() => {
      ["backups", "cloud", "drives", "key", "git", "bloat", "finish", "settings", "logs"].forEach((t, idx) => {
        setTimeout(() => {
          if (!tabLoadedAt[t]) loadTab(t, false, true);
        }, idx * 180);
      });
    }, 300);
  }

  // Live SSE Terminal Drawer
  function setDrawerOpen(open) {
    const d = $("terminal-drawer");
    d.classList.toggle("open", open);
    $("btn-collapse-term").textContent = open ? "Collapse" : "Expand";
  }
  $("drawer-toggle").addEventListener("click", (e) => {
    if (e.target.id === "btn-clear-term") return;
    setDrawerOpen(!$("terminal-drawer").classList.contains("open"));
  });
  $("btn-clear-term").addEventListener("click", (e) => {
    e.stopPropagation();
    $("terminal-output").textContent = "";
  });

  function streamJobByID(jobId, title, onDone) {
    setDrawerOpen(true);
    $("terminal-output").textContent = "";
    $("job-status-dot").className = "status-dot running";
    $("job-title").textContent = title;
    $("job-subtitle").textContent = "Streaming live output";

    if (activeEventSource) activeEventSource.close();
    const es = new EventSource(`/api/jobs/${encodeURIComponent(jobId)}/stream?token=${encodeURIComponent(TOKEN)}`);
    activeEventSource = es;

    es.addEventListener("log", (ev) => {
      const d = JSON.parse(ev.data);
      const out = $("terminal-output");
      out.textContent += d.line + "\n";
      out.scrollTop = out.scrollHeight;
    });
    es.addEventListener("done", (ev) => {
      const d = JSON.parse(ev.data);
      es.close();
      activeEventSource = null;
      if (d.exit_code === 0) {
        $("job-status-dot").className = "status-dot ok";
        $("job-subtitle").textContent = "Completed successfully";
        toast(title + " completed", "ok");
      } else {
        $("job-status-dot").className = "status-dot err";
        $("job-subtitle").textContent = "Finished with errors (exit " + d.exit_code + ")";
        toast(title + " failed — check live output", "err");
      }
      invalidateClientCache("overview", "backups", "drives", "git", "logs");
      loadOverview(false, true);
      if (onDone) onDone(d);
    });
    es.onerror = () => {
      es.close();
      activeEventSource = null;
    };
  }

  async function runJob(payload, onDone) {
    payload.debug = $("global-debug-toggle").checked;
    setDrawerOpen(true);
    $("terminal-output").textContent = "";
    $("job-status-dot").className = "status-dot running";
    $("job-title").textContent = "Starting...";
    $("job-subtitle").textContent = "Streaming live output";

    try {
      const resp = await api("/api/run", { method: "POST", body: payload });
      streamJobByID(resp.job_id, resp.title, onDone);
    } catch (err) {
      $("job-status-dot").className = "status-dot err";
      $("job-subtitle").textContent = err.message;
      toast(err.message, "err");
    }
  }

  // Loaders
  async function loadOverview(force = false, silent = false) {
    try {
      const d = await api(withRefresh("/api/overview", force));
      tabLoadedAt.overview = Date.now();
      $("sidebar-version").textContent = "Version " + d.version;
      $("sidebar-host").textContent = d.hostname || "localhost";

      const score = Math.max(0, Math.min(100, d.readiness_score || 0));
      const circumference = 326.7;
      const ring = $("readiness-ring");
      ring.style.strokeDashoffset = (circumference * (1 - score / 100)).toFixed(1);
      ring.style.stroke = score >= 90 ? "var(--ok)" : score >= 65 ? "var(--warn)" : "var(--danger)";
      $("readiness-score").textContent = score + "%";
      $("readiness-headline").textContent =
        score >= 90 ? "Ready to reset" :
        score >= 65 ? "Almost ready" : "Not safe to reset yet";
      $("readiness-desc").textContent =
        score >= 90
          ? "Your backup, recovery key, Git repos and off-device copy all look good."
          : "Fix the items below to get to 100%.";

      const blockersEl = $("readiness-blockers");
      blockersEl.innerHTML = "";
      (d.blockers || []).forEach((b) => {
        const row = document.createElement("div");
        row.className = "blocker-item";
        row.innerHTML = `<span>${esc(b.text)}</span><button class="btn btn-xs btn-secondary">${esc(b.label)}</button>`;
        row.querySelector("button").addEventListener("click", () => {
          if (b.action.startsWith("tab:")) switchTab(b.action.slice(4));
          else if (b.action === "backup") runJob({ action: "backup", vault_wip: true });
          else if (b.action === "init") runJob({ action: "init" });
        });
        blockersEl.appendChild(row);
      });

      const pct = d.disk_total_bytes > 0 ? Math.round((d.disk_used_bytes / d.disk_total_bytes) * 100) : 0;
      $("disk-used").textContent = fmtBytes(d.disk_used_bytes);
      $("disk-free").textContent = fmtBytes(d.disk_free_bytes);
      $("disk-total").textContent = fmtBytes(d.disk_total_bytes);
      $("disk-pct-pill").textContent = pct + "% used";
      $("disk-pct-pill").className = "pill " + (pct >= 88 ? "danger" : pct >= 75 ? "warn" : "ok");
      const fill = $("disk-bar-fill");
      fill.style.width = pct + "%";
      fill.classList.toggle("danger", pct >= 85);

      const onb = $("onboarding-banner");
      if (onb) onb.hidden = !d.needs_onboarding;

      $("badge-backups").textContent = d.backup_count;
      if (d.latest_backup) {
        $("kpi-backup").textContent = fmtBytes(d.latest_backup.size);
        $("kpi-backup-sub").textContent = `${d.latest_backup.age} • ${d.backup_count} saved`;
      } else {
        $("kpi-backup").textContent = "None";
        $("kpi-backup-sub").textContent = "Run your first backup";
      }

      if ($("kpi-cloud")) {
        if (d.cloud_enabled) {
          $("kpi-cloud").textContent = d.schedule_daemon_installed ? `Auto (${d.schedule_interval || "6h"})` : "Connected";
          $("kpi-cloud-sub").textContent = d.cloud_bucket ? `Bucket: ${d.cloud_bucket}` : "S3-compatible";
        } else if (d.schedule_daemon_installed) {
          $("kpi-cloud").textContent = `Local (${d.schedule_interval || "6h"})`;
          $("kpi-cloud-sub").textContent = "Add R2 / B2 / S3 for cloud";
        } else {
          $("kpi-cloud").textContent = "Not Set";
          $("kpi-cloud-sub").textContent = "Configure R2 / B2 / S3";
        }
      }

      $("kpi-git").textContent = d.git_attention === 0 ? `${d.git_total} Clean` : `${d.git_attention} Attention`;
      $("kpi-git-sub").textContent = `${d.git_total} repositories tracked`;
      $("badge-git").hidden = d.git_attention === 0;
      $("badge-git").textContent = d.git_attention;

      $("kpi-drives").textContent = `${d.drives_mounted} / ${d.drives_registered}`;
      $("kpi-drives-sub").textContent = d.drives_registered > 0 ? "Mounted / Registered" : "Register an SSD for auto-sync";
      $("badge-drives").hidden = d.drives_mounted === 0;
      $("badge-drives").textContent = d.drives_mounted;

      $("kpi-key").textContent = d.has_key ? (d.has_escrow ? "Protected" : "No Escrow") : "Missing";
      $("kpi-key-sub").textContent = d.has_escrow ? "Key + passphrase escrow ready" : "Create passphrase escrow";
    } catch (err) {
      if (!silent) toast("Overview error: " + err.message, "err");
    }
  }

  async function loadBackups(force = false, silent = false) {
    try {
      const d = await api(withRefresh("/api/backups", force));
      tabLoadedAt.backups = Date.now();
      $("backups-dir-label").textContent = d.backup_dir || "";
      const tbody = $("backups-tbody");
      const sel = $("phoenix-backup-select");
      const irSel = $("ir-backup-select");
      tbody.innerHTML = "";
      sel.innerHTML = "";
      irSel.innerHTML = "";

      const list = d.backups || [];
      if (list.length === 0) {
        tbody.innerHTML = `<tr><td colspan="6" class="muted">No backups found yet. Create one above!</td></tr>`;
        sel.innerHTML = `<option value="1">No backups available</option>`;
        irSel.innerHTML = `<option value="1">No backups available</option>`;
        return;
      }

      list.forEach((b) => {
        [sel, irSel].forEach((s) => {
          const opt = document.createElement("option");
          opt.value = b.name;
          opt.textContent = `#${b.index} ${b.name} (${fmtBytes(b.size)}, ${b.age})`;
          s.appendChild(opt);
        });

        const tr = document.createElement("tr");
        tr.innerHTML = `
          <td>${b.index}</td>
          <td class="mono">${esc(b.name)}</td>
          <td>${fmtBytes(b.size)}</td>
          <td>${esc(b.age)}</td>
          <td>${b.encrypted ? '<span class="pill ok">age</span>' : '<span class="pill warn">plain</span>'}</td>
          <td>
            <div class="btn-row">
              <button class="btn btn-xs btn-primary" data-inspect="${esc(b.name)}">Interactive Restore</button>
              <button class="btn btn-xs btn-secondary" data-verify="${esc(b.name)}">Verify</button>
              <button class="btn btn-xs btn-ghost" data-phoenix-dry="${esc(b.name)}">Preview restore</button>
            </div>
          </td>
        `;
        tbody.appendChild(tr);
      });

      tbody.querySelectorAll("[data-inspect]").forEach((btn) => {
        btn.addEventListener("click", () => {
          $("ir-backup-select").value = btn.dataset.inspect;
          $("interactive-restore-card").scrollIntoView({ behavior: "smooth", block: "start" });
          inspectBackupForStudio(btn.dataset.inspect);
        });
      });
      tbody.querySelectorAll("[data-verify]").forEach((btn) => {
        btn.addEventListener("click", () => runJob({ action: "verify", backup: btn.dataset.verify }));
      });
      tbody.querySelectorAll("[data-phoenix-dry]").forEach((btn) => {
        btn.addEventListener("click", () => runJob({ action: "phoenix", backup: btn.dataset.phoenixDry, dry_run: true, prune_unused: true }));
      });
    } catch (err) {
      if (!silent) toast("Backups error: " + err.message, "err");
    }
  }

  // =========================================================================
  // INTERACTIVE SELECTIVE RESTORE STUDIO
  // =========================================================================
  const irState = {
    backup: "",
    files: [],
    selectedFiles: new Set(),
    fileCat: "All",
    brew: [],
    selectedBrew: new Set(),
    brewFilter: "all",
    repos: [],
    selectedRepos: new Set(),
    caps: {}
  };

  document.querySelectorAll(".ir-subtab").forEach((btn) => {
    btn.addEventListener("click", () => {
      document.querySelectorAll(".ir-subtab").forEach((b) => b.classList.toggle("active", b === btn));
      document.querySelectorAll(".ir-pane").forEach((p) => p.classList.toggle("active", p.id === "ir-pane-" + btn.dataset.irtab));
    });
  });

  async function inspectBackupForStudio(backupName) {
    const target = backupName || $("ir-backup-select").value || "1";
    const pass = $("ir-passphrase").value || "";
    $("ir-empty").hidden = false;
    $("ir-empty").textContent = `Decrypting & inspecting ${target}...`;
    $("ir-studio").hidden = true;

    try {
      const d = await api("/api/backups/inspect", { method: "POST", body: { backup: target, passphrase: pass } });

      irState.backup = d.backup_name;
      irState.files = d.files || [];
      irState.selectedFiles = new Set(irState.files.map((f) => f.backup_path));
      irState.fileCat = "All";

      irState.brew = d.brew_items || [];
      irState.selectedBrew = new Set(irState.brew.filter((b) => b.default_selected).map((b) => b.raw_line));
      irState.brewFilter = "all";

      irState.repos = d.git_repos || [];
      irState.selectedRepos = new Set(irState.repos.filter((r) => r.default_selected).map((r) => r.path));
      irState.caps = d.capabilities || {};

      // Populate category chips for files
      const cats = ["All", ...Array.from(new Set(irState.files.map((f) => f.category)))];
      const catWrap = $("ir-file-cats");
      catWrap.innerHTML = "";
      cats.forEach((c) => {
        const chip = document.createElement("button");
        chip.className = "chip" + (c === "All" ? " active" : "");
        chip.textContent = c;
        chip.addEventListener("click", () => {
          irState.fileCat = c;
          catWrap.querySelectorAll(".chip").forEach((x) => x.classList.toggle("active", x === chip));
          renderIRFiles();
        });
        catWrap.appendChild(chip);
      });

      // System toggles
      $("ir-opt-defaults").checked = !!irState.caps.has_macos_defaults;
      $("ir-opt-defaults").disabled = !irState.caps.has_macos_defaults;
      $("ir-opt-vscode").checked = !!irState.caps.has_vscode;
      $("ir-opt-vscode").disabled = !irState.caps.has_vscode;
      $("ir-lbl-vscode").textContent = `Install VS Code extensions (${irState.caps.vscode_count || 0} found)`;
      $("ir-opt-mas").checked = false;
      $("ir-opt-mas").disabled = !irState.caps.has_mas;
      $("ir-lbl-mas").textContent = `Install Mac App Store apps (${irState.caps.mas_count || 0} found)`;
      $("ir-opt-npm").checked = false;
      $("ir-opt-npm").disabled = !irState.caps.has_npm;
      $("ir-lbl-npm").textContent = `Install NPM global packages (${irState.caps.npm_count || 0} found)`;

      $("ir-empty").hidden = true;
      $("ir-studio").hidden = false;
      renderIRFiles();
      renderIRBrew();
      renderIRRepos();
      updateIRSummary();
    } catch (err) {
      $("ir-empty").hidden = false;
      $("ir-empty").textContent = "Inspection failed: " + err.message;
      toast(err.message, "err");
    }
  }

  function getFilteredIRFiles() {
    const q = $("ir-file-search").value.trim().toLowerCase();
    return irState.files.filter((f) => {
      if (irState.fileCat !== "All" && f.category !== irState.fileCat) return false;
      if (q && !f.original_path.toLowerCase().includes(q) && !f.category.toLowerCase().includes(q)) return false;
      return true;
    });
  }

  function renderIRFiles() {
    const listEl = $("ir-files-list");
    listEl.innerHTML = "";
    const visible = getFilteredIRFiles();
    if (visible.length === 0) {
      listEl.innerHTML = `<div class="ir-row muted">No matching files in this archive.</div>`;
    } else {
      visible.forEach((f) => {
        const row = document.createElement("label");
        row.className = "ir-row";
        const checked = irState.selectedFiles.has(f.backup_path) ? "checked" : "";
        row.innerHTML = `
          <div class="ir-row-left">
            <input type="checkbox" data-bp="${esc(f.backup_path)}" ${checked} />
            <span class="pill">${esc(f.category)}</span>
            <span class="mono ir-path">${esc(f.original_path)}</span>
          </div>
          <span class="muted mono">${f.is_dir ? "dir" : fmtBytes(f.size)}</span>
        `;
        row.querySelector("input").addEventListener("change", (e) => {
          if (e.target.checked) irState.selectedFiles.add(f.backup_path);
          else irState.selectedFiles.delete(f.backup_path);
          updateIRSummary();
        });
        listEl.appendChild(row);
      });
    }
    updateIRSummary();
  }

  function getFilteredIRBrew() {
    const q = $("ir-brew-search").value.trim().toLowerCase();
    return irState.brew.filter((b) => {
      if (irState.brewFilter === "brew" && b.type !== "brew" && b.type !== "tap") return false;
      if (irState.brewFilter === "cask" && b.type !== "cask" && b.type !== "mas") return false;
      if (irState.brewFilter === "stale" && b.default_selected) return false;
      if (q && !b.name.toLowerCase().includes(q) && !b.type.toLowerCase().includes(q)) return false;
      return true;
    });
  }

  function renderIRBrew() {
    const listEl = $("ir-brew-list");
    listEl.innerHTML = "";
    const visible = getFilteredIRBrew();
    if (visible.length === 0) {
      listEl.innerHTML = `<div class="ir-row muted">No Homebrew entries match this filter.</div>`;
    } else {
      visible.forEach((b) => {
        const row = document.createElement("label");
        row.className = "ir-row";
        const checked = irState.selectedBrew.has(b.raw_line) ? "checked" : "";
        let badgeHtml = "";
        if (b.usage_badge) {
          const cls = (b.tier === "active") ? "ok" : (b.tier === "occasional" ? "info" : "warn");
          badgeHtml = `<span class="pill ${cls}">${esc(b.usage_badge)}</span>`;
        }
        row.innerHTML = `
          <div class="ir-row-left">
            <input type="checkbox" ${checked} />
            <span class="pill">${esc(b.type)}</span>
            <strong class="mono">${esc(b.name)}</strong>
          </div>
          <div>${badgeHtml}</div>
        `;
        row.querySelector("input").addEventListener("change", (e) => {
          if (e.target.checked) irState.selectedBrew.add(b.raw_line);
          else irState.selectedBrew.delete(b.raw_line);
          updateIRSummary();
        });
        listEl.appendChild(row);
      });
    }
    updateIRSummary();
  }

  function renderIRRepos() {
    const listEl = $("ir-repos-list");
    listEl.innerHTML = "";
    const q = $("ir-repo-search").value.trim().toLowerCase();
    const visible = irState.repos.filter((r) => !q || r.short_path.toLowerCase().includes(q) || r.remote_url.toLowerCase().includes(q));
    if (visible.length === 0) {
      listEl.innerHTML = `<div class="ir-row muted">No cloneable Git repositories in this archive.</div>`;
    } else {
      visible.forEach((r) => {
        const row = document.createElement("label");
        row.className = "ir-row";
        const checked = irState.selectedRepos.has(r.path) ? "checked" : "";
        row.innerHTML = `
          <div class="ir-row-left">
            <input type="checkbox" ${checked} />
            <strong class="mono">${esc(r.short_path)}</strong>
            <code>${esc(r.branch || "main")}</code>
          </div>
          <span class="pill ${r.default_selected ? "ok" : "warn"}">${esc(r.badge)}</span>
        `;
        row.querySelector("input").addEventListener("change", (e) => {
          if (e.target.checked) irState.selectedRepos.add(r.path);
          else irState.selectedRepos.delete(r.path);
          updateIRSummary();
        });
        listEl.appendChild(row);
      });
    }
    updateIRSummary();
  }

  function updateIRSummary() {
    $("ir-count-files").textContent = `${irState.selectedFiles.size}/${irState.files.length}`;
    $("ir-count-brew").textContent = `${irState.selectedBrew.size}/${irState.brew.length}`;
    $("ir-count-repos").textContent = `${irState.selectedRepos.size}/${irState.repos.length}`;
    $("ir-summary-line").textContent =
      `Selected: ${irState.selectedFiles.size} files, ${irState.selectedBrew.size} Homebrew entries, ${irState.selectedRepos.size} Git repos (${irState.backup})`;
  }

  async function executeInteractiveRestore(dryRun) {
    if (!irState.backup) return toast("Inspect a backup first", "err");
    const brewAppCount = irState.brew.filter((b) => b.type !== "tap" && irState.selectedBrew.has(b.raw_line)).length;
    const hasBrewApps = irState.brew.some((b) => b.type !== "tap");
    const brewWarning = hasBrewApps && brewAppCount === 0
      ? "Warning: 0 Homebrew apps selected, nothing will be installed.\n\n"
      : "";
    if (brewWarning) toast("0 Homebrew apps selected, nothing will be installed", "err");
    if (!dryRun && !confirm(`${brewWarning}Restore ${irState.selectedFiles.size} files, ${brewAppCount} Homebrew apps, and ${irState.selectedRepos.size} repos from ${irState.backup}?`)) {
      return;
    }

    const payload = {
      backup: irState.backup,
      passphrase: $("ir-passphrase").value || "",
      dry_run: dryRun,
      debug: $("global-debug-toggle").checked,
      plan: {
        restore_files: irState.selectedFiles.size > 0,
        selected_backup_paths: Array.from(irState.selectedFiles),
        restore_macos_defaults: $("ir-opt-defaults").checked && !$("ir-opt-defaults").disabled,
        install_homebrew: irState.selectedBrew.size > 0,
        selected_brew_lines: Array.from(irState.selectedBrew),
        clone_repos: irState.selectedRepos.size > 0,
        selected_repo_paths: Array.from(irState.selectedRepos),
        install_vscode: $("ir-opt-vscode").checked && !$("ir-opt-vscode").disabled,
        install_mas: $("ir-opt-mas").checked && !$("ir-opt-mas").disabled,
        install_npm: $("ir-opt-npm").checked && !$("ir-opt-npm").disabled
      }
    };

    try {
      const resp = await api("/api/restore/interactive", { method: "POST", body: payload });
      streamJobByID(resp.job_id, resp.title);
    } catch (err) {
      toast(err.message, "err");
    }
  }

  $("btn-ir-inspect").addEventListener("click", () => inspectBackupForStudio());
  $("ir-file-search").addEventListener("input", renderIRFiles);
  $("btn-ir-files-all").addEventListener("click", () => {
    getFilteredIRFiles().forEach((f) => irState.selectedFiles.add(f.backup_path));
    renderIRFiles();
  });
  $("btn-ir-files-none").addEventListener("click", () => {
    getFilteredIRFiles().forEach((f) => irState.selectedFiles.delete(f.backup_path));
    renderIRFiles();
  });

  $("ir-brew-search").addEventListener("input", renderIRBrew);
  document.querySelectorAll("#ir-brew-filters .chip").forEach((chip) => {
    chip.addEventListener("click", () => {
      irState.brewFilter = chip.dataset.bf;
      document.querySelectorAll("#ir-brew-filters .chip").forEach((c) => c.classList.toggle("active", c === chip));
      renderIRBrew();
    });
  });
  $("btn-ir-brew-spring").addEventListener("click", () => {
    irState.selectedBrew = new Set(irState.brew.filter((b) => b.default_selected).map((b) => b.raw_line));
    renderIRBrew();
    toast("Unused apps unchecked.");
  });
  $("btn-ir-brew-all").addEventListener("click", () => {
    irState.brew.forEach((b) => irState.selectedBrew.add(b.raw_line));
    renderIRBrew();
  });
  $("btn-ir-brew-none").addEventListener("click", () => {
    irState.selectedBrew.clear();
    renderIRBrew();
  });

  $("ir-repo-search").addEventListener("input", renderIRRepos);
  $("btn-ir-repos-active").addEventListener("click", () => {
    irState.selectedRepos = new Set(irState.repos.filter((r) => r.default_selected).map((r) => r.path));
    renderIRRepos();
  });
  $("btn-ir-repos-all").addEventListener("click", () => {
    irState.repos.forEach((r) => irState.selectedRepos.add(r.path));
    renderIRRepos();
  });
  $("btn-ir-repos-none").addEventListener("click", () => {
    irState.selectedRepos.clear();
    renderIRRepos();
  });

  $("btn-ir-dryrun").addEventListener("click", () => executeInteractiveRestore(true));
  $("btn-ir-execute").addEventListener("click", () => executeInteractiveRestore(false));

  // =========================================================================
  // REMAINING TABS (CACHED)
  // =========================================================================
  async function loadBloat(force = false, silent = false) {
    if (!tabLoadedAt.bloat && !silent) {
      $("bloat-bars").innerHTML = `<p class="muted">Scanning macOS storage &amp; APFS snapshots...</p>`;
    }
    try {
      const d = await api(withRefresh("/api/bloat", force));
      tabLoadedAt.bloat = Date.now();
      const bloat = d.bloat || {};
      const snaps = bloat.apfs_snapshots || [];
      const alertEl = $("apfs-alert");
      if (snaps.length > 0) {
        alertEl.hidden = false;
        alertEl.innerHTML = `
          <div><strong>${snaps.length} APFS Local Snapshot(s) detected</strong> — often 50–150 GB of invisible macOS "System Data".</div>
          <div class="btn-row">
            <button class="btn btn-xs btn-primary" id="btn-thin-apfs">Thin snapshots now</button>
            <button class="btn btn-xs btn-secondary" id="btn-copy-apfs">Copy command</button>
          </div>
        `;
        $("btn-thin-apfs").addEventListener("click", async (ev) => {
          const btn = ev.currentTarget;
          btn.disabled = true;
          btn.textContent = "Thinning...";
          try {
            await api("/api/bloat/thin-apfs", { method: "POST" });
            toast("APFS local snapshots thinned");
            loadBloat(true);
            loadOverview(true, true);
          } catch (err) {
            toast(err.message, "err");
          } finally {
            btn.disabled = false;
            btn.textContent = "Thin snapshots now";
          }
        });
        $("btn-copy-apfs").addEventListener("click", () => {
          navigator.clipboard?.writeText("sudo tmutil deletelocalsnapshots /");
          toast("Copied APFS reclaim command");
        });
      } else {
        alertEl.hidden = true;
      }

      $("bloat-total-pill").textContent = fmtBytes(bloat.total_reclaimable_bytes) + " reclaimable";
      const items = bloat.items || [];
      const barsEl = $("bloat-bars");
      barsEl.innerHTML = "";
      if (items.length === 0) {
        barsEl.innerHTML = `<p class="muted">No major regenerable bloat directories detected.</p>`;
      } else {
        const maxB = Math.max(...items.map((x) => x.bytes), 1);
        items.forEach((it) => {
          const pct = Math.max(4, Math.round((it.bytes / maxB) * 100));
          const row = document.createElement("div");
          row.className = "bloat-row";
          const cleanBtnHTML = it.cleanable
            ? `<button class="btn btn-xs btn-primary" data-clean-id="${esc(it.id)}">Clean now</button>`
            : "";
          row.innerHTML = `
            <div class="bloat-meta">
              <div class="bloat-title-col">
                <strong>${esc(it.name)}</strong>
                <span class="bloat-hint">${esc(it.reclaim_hint)}</span>
              </div>
              <div class="bloat-right">
                <span class="bloat-size">${fmtBytes(it.bytes)}</span>
                ${cleanBtnHTML}
                <button class="btn btn-xs btn-ghost" data-reveal-path="${esc(it.path)}">Finder</button>
              </div>
            </div>
            <div class="bloat-track"><div class="bloat-fill" style="width:${pct}%"></div></div>
          `;
          const cleanBtn = row.querySelector("[data-clean-id]");
          if (cleanBtn) {
            cleanBtn.addEventListener("click", async () => {
              if (it.confirm_text && !confirm(it.confirm_text)) return;
              cleanBtn.disabled = true;
              cleanBtn.textContent = "Cleaning...";
              try {
                const r = await api("/api/bloat/clean", { method: "POST", body: { id: it.id } });
                toast(`Cleaned ${it.name}${r.output ? ": " + r.output.split("\n")[0] : ""}`);
                loadBloat(true);
                loadOverview(true, true);
              } catch (err) {
                toast("Clean failed: " + err.message, "err");
                cleanBtn.disabled = false;
                cleanBtn.textContent = "Clean now";
              }
            });
          }
          row.querySelector("[data-reveal-path]").addEventListener("click", async () => {
            await api("/api/bloat/reveal", { method: "POST", body: { path: it.path } });
          });
          barsEl.appendChild(row);
        });
      }

      $("orphan-total-pill").textContent = fmtBytes(d.orphan_bytes) + " total";
      const otbody = $("orphans-tbody");
      otbody.innerHTML = "";
      const orphans = d.orphans || [];
      if (orphans.length === 0) {
        otbody.innerHTML = `<tr><td colspan="5" class="muted">No unsynced orphan files found!</td></tr>`;
      } else {
        orphans.forEach((g) => {
          const sample = (g.sample_paths && g.sample_paths[0]) ? g.sample_paths[0].split("/").pop() : "";
          const tr = document.createElement("tr");
          tr.innerHTML = `
            <td><input type="checkbox" class="orphan-cat-cb" value="${esc(g.category)}" checked /></td>
            <td><strong>${esc(g.category)}</strong></td>
            <td>${g.count}</td>
            <td>${fmtBytes(g.total_bytes)}</td>
            <td class="mono muted">${esc(sample)}</td>
          `;
          otbody.appendChild(tr);
        });
      }
    } catch (err) {
      if (!silent) toast("Bloat scan error: " + err.message, "err");
    }
  }

  let cachedGitRepos = [];
  async function loadGit(force = false, silent = false) {
    if (!tabLoadedAt.git && !silent) {
      $("git-tbody").innerHTML = `<tr><td colspan="4" class="muted">Scanning Git repositories...</td></tr>`;
    }
    try {
      const d = await api(withRefresh("/api/git", force));
      tabLoadedAt.git = Date.now();
      cachedGitRepos = d.repos || [];
      renderGitTable();
    } catch (err) {
      if (!silent) toast("Git scan error: " + err.message, "err");
    }
  }

  let activeGitRepo = null;

  async function openGitWorkbench(repo) {
    activeGitRepo = repo;
    const wb = $("git-workbench");
    wb.hidden = false;
    $("git-wb-title").textContent = repo.short_path.split("/").pop() || repo.short_path;
    $("git-wb-path").textContent = `${repo.short_path} (${repo.branch || "HEAD"})`;
    $("git-wb-output").textContent = "Inspecting git status and diff...";
    $("git-wb-msg").value = repo.dirty ? "wip: save changes before backup" : "";
    wb.scrollIntoView({ behavior: "smooth", block: "nearest" });

    try {
      const info = await api(`/api/git/inspect?path=${encodeURIComponent(repo.path)}`);
      const sections = [];
      if (info.status) sections.push("Status:\n" + info.status);
      if (info.diff) sections.push("Diff summary:\n" + info.diff);
      if (info.unpushed) sections.push("Unpushed commits:\n" + info.unpushed);
      $("git-wb-output").textContent = sections.join("\n\n") || "Working tree is clean.";
    } catch (err) {
      $("git-wb-output").textContent = "Inspect error: " + err.message;
    }
  }

  async function runGitQuickAction(action, repoPath, message = "", btn = null) {
    const origText = btn ? btn.textContent : "";
    if (btn) {
      btn.disabled = true;
      btn.textContent = "Working...";
    }
    try {
      const r = await api("/api/git/action", { method: "POST", body: { action, path: repoPath, message } });
      if (action === "push_all") {
        const failNote = (r.failed && r.failed.length) ? ` (${r.failed.length} failed)` : "";
        toast(`Pushed ${r.pushed || 0} repo(s)${failNote}`);
      } else if (action !== "open_finder" && action !== "open_terminal") {
        toast(`Git ${action.replace("_", " & ")} succeeded`);
      }
      if (action !== "open_finder" && action !== "open_terminal") {
        await loadGit(true);
        loadOverview(true, true);
        if (activeGitRepo && activeGitRepo.path === repoPath) {
          const updated = cachedGitRepos.find((x) => x.path === repoPath);
          if (updated) openGitWorkbench(updated);
          else $("git-workbench").hidden = true;
        }
      }
    } catch (err) {
      toast(err.message, "err");
    } finally {
      if (btn) {
        btn.disabled = false;
        btn.textContent = origText;
      }
    }
  }

  function renderGitTable() {
    const onlyAttn = $("git-only-attention").checked;
    const list = onlyAttn ? cachedGitRepos.filter((r) => r.needs_attention) : cachedGitRepos;
    const tbody = $("git-tbody");
    tbody.innerHTML = "";
    if (list.length === 0) {
      tbody.innerHTML = `<tr><td colspan="4" class="muted">${onlyAttn ? "All repositories are clean and pushed." : "No repositories found."}</td></tr>`;
      return;
    }
    list.forEach((r) => {
      const pills = [];
      if (r.dirty) pills.push(`<span class="pill warn">dirty</span>`);
      if (r.unpushed_count > 0) pills.push(`<span class="pill danger">${r.unpushed_count} unpushed</span>`);
      if (r.stash_count > 0) pills.push(`<span class="pill warn">${r.stash_count} stash</span>`);
      if (r.local_only) pills.push(`<span class="pill danger">local-only</span>`);
      if (!r.has_upstream && !r.local_only) pills.push(`<span class="pill info">no upstream</span>`);
      if (pills.length === 0) pills.push(`<span class="pill ok">clean</span>`);

      const tr = document.createElement("tr");
      const canPush = !r.local_only && r.remote_url && (r.unpushed_count > 0 || !r.has_upstream);
      tr.innerHTML = `
        <td>
          <div class="mono">${esc(r.short_path)}</div>
          <div class="muted" style="font-size:11.5px">${esc(r.remote_url || "local only")}</div>
        </td>
        <td><code>${esc(r.branch || "-")}</code></td>
        <td><div class="btn-row">${pills.join("")}</div></td>
        <td>
          <div class="btn-row">
            ${canPush ? `<button class="btn btn-xs btn-primary" data-git-push>Push</button>` : ""}
            ${r.dirty ? `<button class="btn btn-xs btn-secondary" data-git-commit>Commit &amp; Push</button>` : ""}
            ${r.dirty ? `<button class="btn btn-xs btn-ghost" data-git-stash>Stash</button>` : ""}
            <button class="btn btn-xs btn-ghost" data-git-inspect>Diff</button>
            <button class="btn btn-xs btn-ghost" data-git-term>Terminal</button>
          </div>
        </td>
      `;
      tr.querySelector("[data-git-push]")?.addEventListener("click", (ev) => runGitQuickAction("push", r.path, "", ev.currentTarget));
      tr.querySelector("[data-git-commit]")?.addEventListener("click", () => {
        openGitWorkbench(r);
        setTimeout(() => $("git-wb-msg")?.focus(), 80);
      });
      tr.querySelector("[data-git-stash]")?.addEventListener("click", (ev) => runGitQuickAction("stash", r.path, "", ev.currentTarget));
      tr.querySelector("[data-git-inspect]")?.addEventListener("click", () => openGitWorkbench(r));
      tr.querySelector("[data-git-term]")?.addEventListener("click", () => runGitQuickAction("open_terminal", r.path));
      tbody.appendChild(tr);
    });
  }

  async function loadDrives(force = false, silent = false) {
    try {
      const d = await api(withRefresh("/api/drives", force));
      tabLoadedAt.drives = Date.now();
      const dp = $("daemon-status-pill");
      dp.textContent = d.daemon_installed ? "StartOnMount Daemon: Active" : "StartOnMount Daemon: Not Installed";
      dp.className = "pill " + (d.daemon_installed ? "ok" : "warn");
      const toggleBtn = $("btn-toggle-drive-daemon");
      if (toggleBtn) {
        toggleBtn.dataset.installed = d.daemon_installed ? "1" : "0";
        toggleBtn.textContent = d.daemon_installed ? "Uninstall Daemon" : "Install StartOnMount Daemon";
      }

      const grid = $("drives-grid");
      grid.innerHTML = "";
      const list = d.drives || [];
      if (list.length === 0) {
        grid.innerHTML = `<p class="muted">No drives registered yet. Plug in an external SSD and register it below.</p>`;
      } else {
        list.forEach((drv) => {
          const card = document.createElement("div");
          card.className = "drive-card";
          card.innerHTML = `
            <div class="card-header-row" style="margin-bottom:0">
              <strong>${esc(drv.name)}</strong>
              <span class="pill ${drv.mounted ? "ok" : ""}">${drv.mounted ? "Mounted" : "Disconnected"}</span>
            </div>
            <div class="mono muted">${esc(drv.mount_path || drv.uuid)}</div>
            <div class="muted" style="font-size:12px">
              Free: <strong>${drv.mounted ? fmtBytes(drv.free_bytes) : "--"}</strong> &nbsp;•&nbsp; Last sync: <strong>${esc(drv.last_sync || "never")}</strong>
            </div>
            <div class="btn-row">
              <button class="btn btn-xs btn-primary" data-sync="${esc(drv.name)}" ${drv.mounted ? "" : "disabled"}>Sync + Verify</button>
              <button class="btn btn-xs btn-danger" data-unreg="${esc(drv.uuid)}">Unregister</button>
            </div>
          `;
          grid.appendChild(card);
        });
        grid.querySelectorAll("[data-sync]").forEach((btn) => {
          btn.addEventListener("click", () => runJob({ action: "drive-sync", drive: btn.dataset.sync, verify: true }, () => loadDrives(true)));
        });
        grid.querySelectorAll("[data-unreg]").forEach((btn) => {
          btn.addEventListener("click", async () => {
            await api("/api/drives/unregister", { method: "POST", body: { target: btn.dataset.unreg } });
            toast("Drive unregistered");
            loadDrives(true);
            loadOverview(true, true);
          });
        });
      }

      const avail = $("available-volumes");
      avail.innerHTML = "";
      (d.available_volumes || []).forEach((v) => {
        const b = document.createElement("button");
        b.className = "btn btn-sm btn-secondary";
        b.textContent = `+ Register ${v.name} (${fmtBytes(v.free_bytes)} free)`;
        b.addEventListener("click", () => registerDrivePath(v.mount_path));
        avail.appendChild(b);
      });
    } catch (err) {
      if (!silent) toast("Drives error: " + err.message, "err");
    }
  }

  async function registerDrivePath(mountPath) {
    try {
      const resp = await api("/api/drives/register", {
        method: "POST",
        body: { mount_path: mountPath, auto_sync: true, rescue_kit: true }
      });
      toast(`Registered ${resp.drive.name}!`);
      loadDrives(true);
      loadOverview(true, true);
    } catch (err) {
      toast(err.message, "err");
    }
  }

  async function loadKey(force = false, silent = false) {
    try {
      const d = await api(withRefresh("/api/key", force));
      tabLoadedAt.key = Date.now();
      $("key-info-list").innerHTML = `
        <div class="kv-row"><span class="muted">Key File</span><span class="mono">${esc(d.key_path)}</span></div>
        <div class="kv-row"><span class="muted">Status</span>${d.exists ? '<span class="pill ok">Present</span>' : '<span class="pill danger">Missing</span>'}</div>
        <div class="kv-row"><span class="muted">Public Key</span><span class="mono" style="word-break:break-all">${esc(d.public_key || "-")}</span></div>
        <div class="kv-row"><span class="muted">Passphrase Escrow</span>${d.escrow_exists ? '<span class="pill ok">stash-key.age ready</span>' : '<span class="pill warn">Not created</span>'}</div>
      `;
      if (d.exists) await loadQR(secretQRVisible);
      else $("qr-svg-container").textContent = "Run 'stash init' to generate a key first.";
    } catch (err) {
      if (!silent) toast("Key error: " + err.message, "err");
    }
  }

  async function loadQR(secret) {
    try {
      const d = await api("/api/key/qr?secret=" + (secret ? "1" : "0"));
      $("qr-svg-container").innerHTML = d.svg;
      $("qr-payload-text").textContent = d.label || "";
      $("qr-title").textContent = secret ? "SECRET Recovery Key Card" : "Public Key QR";
      $("qr-warning").hidden = !secret;
      $("btn-toggle-secret-qr").textContent = secret ? "Hide Secret QR" : "Reveal Secret QR";
    } catch (err) {
      $("qr-svg-container").textContent = err.message;
    }
  }

  async function loadFinish(force = false, silent = false) {
    try {
      const d = await api(withRefresh("/api/finish", force));
      tabLoadedAt.finish = Date.now();
      const list = $("finish-list");
      list.innerHTML = "";
      (d.items || []).forEach((it) => {
        const appsHtml = (it.apps || []).map((a) => `<span class="pill info">${esc(a)}</span>`).join("");
        const row = document.createElement("div");
        row.className = "finish-row";
        row.innerHTML = `
          <div>
            <div style="display:flex;align-items:center;gap:8px">
              <span class="pill ${it.done ? "ok" : "warn"}">${it.done ? "Done" : "Check"}</span>
              <strong>${esc(it.title)}</strong>
            </div>
            <div class="muted" style="font-size:12.5px;margin-top:4px">${esc(it.description)}</div>
            ${appsHtml ? `<div class="finish-apps">${appsHtml}</div>` : ""}
            ${it.hint && !it.done ? `<div style="margin-top:6px"><code>${esc(it.hint)}</code></div>` : ""}
          </div>
          <div>
            ${it.deep_link ? `<button class="btn btn-sm btn-secondary" data-open="${esc(it.deep_link)}">Open Settings</button>` : ""}
          </div>
        `;
        list.appendChild(row);
      });
      list.querySelectorAll("[data-open]").forEach((btn) => {
        btn.addEventListener("click", async () => {
          try {
            await api("/api/finish/open", { method: "POST", body: { deep_link: btn.dataset.open } });
            toast("Opened macOS System Settings pane");
          } catch (err) {
            toast(err.message, "err");
          }
        });
      });
    } catch (err) {
      if (!silent) toast("Finish check error: " + err.message, "err");
    }
  }

  async function loadLogs(force = false, silent = false) {
    try {
      const d = await api(withRefresh("/api/logs", force));
      tabLoadedAt.logs = Date.now();
      const listEl = $("logs-list");
      listEl.innerHTML = "";
      const logs = d.logs || [];
      if (logs.length === 0) {
        listEl.innerHTML = `<p class="muted">No debug logs saved yet. Keep "Save --debug logs" enabled and run any action.</p>`;
        return;
      }
      logs.forEach((l) => {
        const div = document.createElement("div");
        div.className = "log-item";
        div.innerHTML = `<strong class="mono">${esc(l.Name)}</strong><span class="muted" style="font-size:11.5px">${fmtBytes(l.Size)} • ${new Date(l.ModTime).toLocaleString()}</span>`;
        div.addEventListener("click", async () => {
          document.querySelectorAll(".log-item").forEach((x) => x.classList.remove("active"));
          div.classList.add("active");
          const v = await api("/api/logs/view?name=" + encodeURIComponent(l.Name));
          activeLogContent = v.content || "";
          $("log-viewer-title").textContent = v.name;
          $("log-viewer-pre").textContent = activeLogContent;
          $("btn-copy-log").disabled = false;
        });
        listEl.appendChild(div);
      });
    } catch (err) {
      if (!silent) toast("Logs error: " + err.message, "err");
    }
  }

  let cloudPresetsCache = [];
  let icloudDefaultPath = "";

  function selectCloudPreset(id, fillDefaults = false) {
    $("cloud-preset").value = id;
    document.querySelectorAll("#cloud-preset-grid .preset-card").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.preset === id);
    });
    const isFolder = id === "icloud" || id === "folder";
    $("cloud-bucket-label").textContent = isFolder ? "Synced Folder Path (iCloud Drive / Dropbox)" : "Bucket Name";
    $("cloud-region-group").hidden = isFolder;
    $("cloud-endpoint-row").hidden = isFolder;
    $("cloud-creds-row").hidden = isFolder;

    const p = cloudPresetsCache.find((x) => x.id === id);
    if (p) {
      $("cloud-preset-help").textContent = p.help_text || "";
      if (isFolder) {
        $("cloud-bucket").placeholder = icloudDefaultPath || "~/Library/Mobile Documents/com~apple~CloudDocs/StashBackups";
        if (fillDefaults && icloudDefaultPath) {
          $("cloud-bucket").value = icloudDefaultPath;
          $("cloud-region").value = "local";
          $("cloud-endpoint").value = "";
        }
      } else {
        $("cloud-bucket").placeholder = "my-mac-stash";
        if (p.endpoint_placeholder) $("cloud-endpoint").placeholder = p.endpoint_placeholder;
        else $("cloud-endpoint").placeholder = "Leave blank for AWS S3";
        if (fillDefaults && p.default_region) {
          $("cloud-region").value = p.default_region;
        }
      }
    }
  }

  function selectScheduleInterval(val) {
    $("sched-interval").value = val;
    document.querySelectorAll("#sched-interval-group .segment-btn").forEach((b) => {
      b.classList.toggle("active", b.dataset.interval === val);
    });
  }

  async function loadCloudAndSchedule(force = false, silent = false) {
    try {
      const [c, s] = await Promise.all([api("/api/cloud"), api("/api/schedule")]);
      tabLoadedAt.cloud = Date.now();
      cloudPresetsCache = c.presets || [];
      icloudDefaultPath = c.icloud_default_path || "";
      const cc = c.cloud || {};
      const preset = cc.preset || (cc.provider === "folder" ? "icloud" : "r2");
      selectCloudPreset(preset, false);
      $("cloud-bucket").value = cc.bucket || (preset === "icloud" ? icloudDefaultPath : "");
      $("cloud-region").value = cc.region || "auto";
      $("cloud-endpoint").value = cc.endpoint || "";
      $("cloud-prefix").value = cc.prefix || "";
      $("cloud-enabled").checked = !!cc.enabled;
      $("cloud-auto-sync").checked = !!cc.auto_sync;
      $("cloud-machine-prefix").checked = cc.machine_prefix !== false;
      $("cloud-sync-escrow").checked = cc.sync_escrow !== false;
      $("cloud-prefix-preview").textContent = c.effective_prefix ? `Path prefix: ${c.effective_prefix}/` : "";
      const cp = $("cloud-cred-pill");
      if (preset === "icloud" || cc.provider === "folder") {
        cp.textContent = c.icloud_available ? "iCloud Drive: Ready" : "Folder Sync";
        cp.className = "pill " + (c.icloud_available ? "ok" : "info");
      } else {
        cp.textContent = c.has_credentials ? "Keychain: Saved" : "Keychain: Not Set";
        cp.className = "pill " + (c.has_credentials ? "ok" : "warn");
      }

      const sc = s.schedule || {};
      $("sched-enabled").checked = !!s.daemon_installed;
      selectScheduleInterval(sc.interval || "6h");
      $("sched-min-batt").value = sc.min_battery_percent || 30;
      $("sched-skip-low-power").checked = sc.skip_on_low_power !== false;
      $("sched-auto-cloud").checked = sc.auto_cloud_sync !== false;
      const sp = $("sched-daemon-pill");
      sp.textContent = s.daemon_installed ? "Scheduler: Active" : "Scheduler: Not Installed";
      sp.className = "pill " + (s.daemon_installed ? "ok" : "warn");

      const pw = s.power || {};
      const pp = $("sched-power-pill");
      if (pw.known) {
        const src = pw.on_ac ? "AC Power" : "Battery";
        pp.textContent = `${src} ${pw.battery_percent}%${pw.low_power_mode ? " (Low Power)" : ""}`;
        pp.className = "pill " + (pw.on_ac ? "ok" : pw.low_power_mode ? "warn" : "info");
      } else {
        pp.textContent = "Power: Desktop";
      }

      const st = s.state || {};
      const parts = [];
      if (st.last_success) parts.push("Last backup: " + new Date(st.last_success).toLocaleString());
      if (st.deferred_reason) parts.push(st.deferred_reason);
      if (st.last_error) parts.push("Error: " + st.last_error);
      $("sched-status-note").textContent = parts.join(" — ") || "Ready for scheduled runs.";
    } catch (err) {
      if (!silent) toast("Cloud/Schedule error: " + err.message, "err");
    }
  }

  async function loadCloudBackups() {
    const tbody = $("cloud-backups-tbody");
    const machineSel = $("cloud-machine-select");
    const machine = machineSel ? machineSel.value : "";
    tbody.innerHTML = `<tr><td colspan="4" class="muted">Fetching backups from cloud destination...</td></tr>`;
    try {
      const qs = machine ? `?machine=${encodeURIComponent(machine)}` : "";
      const d = await api("/api/cloud/backups" + qs);
      $("cloud-escrow-pill").hidden = !d.has_escrow;

      if (machineSel && Array.isArray(d.machines) && d.machines.length > 0) {
        const prev = machineSel.value;
        machineSel.innerHTML = `<option value="">This Mac (default)</option>`;
        d.machines.forEach((m) => {
          const opt = document.createElement("option");
          opt.value = m;
          opt.textContent = "Mac: " + m;
          machineSel.appendChild(opt);
        });
        machineSel.value = prev;
      }

      if (!d.configured) {
        tbody.innerHTML = `<tr><td colspan="4" class="muted">Save your cloud destination settings above first.</td></tr>`;
        return;
      }
      const list = d.backups || [];
      if (list.length === 0) {
        tbody.innerHTML = `<tr><td colspan="4" class="muted">No backups found in ${esc(d.bucket)} yet.</td></tr>`;
        return;
      }
      tbody.innerHTML = "";
      list.forEach((b) => {
        const tr = document.createElement("tr");
        tr.innerHTML = `
          <td class="mono">${esc(b.name)}</td>
          <td>${fmtBytes(b.size)}</td>
          <td class="muted">${b.last_modified ? new Date(b.last_modified).toLocaleString() : "-"}</td>
          <td><button class="btn btn-xs btn-secondary" data-pull="${esc(b.name)}">Pull to Mac</button></td>
        `;
        tr.querySelector("[data-pull]").addEventListener("click", async (ev) => {
          const btn = ev.currentTarget;
          btn.disabled = true;
          btn.textContent = "Downloading...";
          try {
            const r = await api("/api/cloud/pull", { method: "POST", body: { name: b.name, machine } });
            toast(`Downloaded ${r.name}${r.escrow_pulled ? " + stash-key.age" : ""} — ready to restore`);
            loadBackups(true, true);
            switchTab("backups");
          } catch (err) {
            toast("Download failed: " + err.message, "err");
          } finally {
            btn.disabled = false;
            btn.textContent = "Pull to Mac";
          }
        });
        tbody.appendChild(tr);
      });
    } catch (err) {
      tbody.innerHTML = `<tr><td colspan="4" class="muted">Error: ${esc(err.message)}</td></tr>`;
    }
  }

  async function loadSettings(force = false, silent = false) {
    try {
      const [d, sc] = await Promise.all([api("/api/system"), api("/api/config/scope")]);
      tabLoadedAt.settings = Date.now();
      $("sys-login-item").checked = !!d.launch_at_login;
      $("sys-cli-path").textContent = "Resolved CLI: " + (d.cli_path || "stash");

      $("scope-keep-count").value = sc.keep_count || 5;
      $("scope-auto-cleanup").checked = sc.auto_cleanup !== false;
      $("scope-macos-defaults").checked = sc.macos_defaults !== false;
      $("scope-dev-configs").checked = sc.dev_configs !== false;
      $("scope-browsers").checked = !!sc.browsers;
      $("scope-secret-dirs").value = (sc.secret_dirs || []).join(", ");
      $("scope-git-dirs").value = (sc.git_search_dirs || []).join(", ");
      $("scope-extra-dotfiles").value = (sc.additional_dotfiles || []).join(", ");
    } catch (err) {
      if (!silent) toast("Settings error: " + err.message, "err");
    }
  }

  function loadTab(tab, force = false, silent = false) {
    if (tab === "overview") return loadOverview(force, silent);
    if (tab === "backups") return loadBackups(force, silent);
    if (tab === "bloat") return loadBloat(force, silent);
    if (tab === "git") return loadGit(force, silent);
    if (tab === "drives") return loadDrives(force, silent);
    if (tab === "cloud") return loadCloudAndSchedule(force, silent);
    if (tab === "key") return loadKey(force, silent);
    if (tab === "finish") return loadFinish(force, silent);
    if (tab === "settings") return loadSettings(force, silent);
    if (tab === "logs") return loadLogs(force, silent);
  }

  // Wire buttons
  $("btn-refresh").addEventListener("click", () => {
    $("cache-status-pill").textContent = "Refreshing...";
    $("cache-status-pill").className = "pill info";
    loadTab(currentTab, true, false);
  });
  $("btn-quick-backup").addEventListener("click", () => runJob({ action: "backup", vault_wip: true }, () => { if (currentTab === "backups") loadBackups(true); }));
  $("btn-quick-verify").addEventListener("click", () => runJob({ action: "verify", backup: "1" }));
  $("btn-run-preflight").addEventListener("click", () => runJob({ action: "preflight" }));

  $("btn-create-backup").addEventListener("click", () => {
    runJob({
      action: "backup",
      message: $("backup-msg").value,
      vault_wip: $("opt-vault-wip").checked,
      incremental: $("opt-incremental").checked,
      skip_browsers: $("opt-skip-browsers").checked,
      dry_run: $("opt-backup-dryrun").checked
    }, () => loadBackups(true));
  });

  $("btn-phoenix-dryrun").addEventListener("click", () => {
    runJob({
      action: "phoenix",
      backup: $("phoenix-backup-select").value || "1",
      phase: $("phoenix-phase").value,
      prune_unused: $("phoenix-prune").checked,
      passphrase: $("phoenix-passphrase").value,
      dry_run: true
    });
  });

  $("btn-phoenix-run").addEventListener("click", () => {
    const b = $("phoenix-backup-select").value || "1";
    if (!confirm(`Run full restore using ${b}? This will restore files and install selected packages.`)) return;
    const adminPass = $("phoenix-admin-pass").value;
    $("phoenix-admin-pass").value = "";
    runJob({
      action: "phoenix",
      backup: b,
      phase: $("phoenix-phase").value,
      prune_unused: $("phoenix-prune").checked,
      passphrase: $("phoenix-passphrase").value,
      git_auth: $("phoenix-git-auth").value,
      admin_password: adminPass,
      dry_run: false
    });
  });

  $("btn-onboard-init")?.addEventListener("click", async () => {
    try {
      await api("/api/system/init", { method: "POST" });
      toast("Initialized ~/.stash.yaml and ~/.stash.key ✓");
      loadOverview(true);
      loadKey(true, true);
    } catch (err) {
      toast("Init error: " + err.message, "err");
    }
  });
  $("btn-onboard-deps")?.addEventListener("click", () => {
    runJob({ action: "init-deps" }, () => loadOverview(true));
  });

  document.querySelectorAll("#cloud-preset-grid .preset-card").forEach((btn) => {
    btn.addEventListener("click", () => selectCloudPreset(btn.dataset.preset, true));
  });
  document.querySelectorAll("#sched-interval-group .segment-btn").forEach((btn) => {
    btn.addEventListener("click", () => selectScheduleInterval(btn.dataset.interval));
  });
  $("btn-cloud-list-refresh")?.addEventListener("click", loadCloudBackups);

  $("sys-login-item")?.addEventListener("change", async (ev) => {
    try {
      const r = await api("/api/system/login-item", { method: "POST", body: { enabled: ev.target.checked } });
      toast(r.launch_at_login ? "Stash will start quietly in menu bar at login" : "Launch at login disabled");
    } catch (err) {
      toast("Login item error: " + err.message, "err");
      ev.target.checked = !ev.target.checked;
    }
  });
  $("btn-sys-install-cli")?.addEventListener("click", async () => {
    try {
      const r = await api("/api/system/install-cli", { method: "POST" });
      toast("Installed `stash` CLI symlink at " + r.installed_path);
      loadSettings(true);
    } catch (err) {
      toast("CLI install error: " + err.message, "err");
    }
  });
  $("btn-sys-bootstrap")?.addEventListener("click", () => {
    runJob({ action: "init-deps" });
  });

  $("btn-vault-orphans").addEventListener("click", async () => {
    const dest = $("orphan-dest").value.trim();
    if (!dest) return toast("Enter a destination folder (e.g. /Volumes/MySSD/orphans)", "err");
    const cats = Array.from(document.querySelectorAll(".orphan-cat-cb:checked")).map((c) => c.value);
    try {
      const r = await api("/api/orphans/vault", { method: "POST", body: { destination: dest, categories: cats } });
      toast(`Vaulted ${r.copied_files} files (${fmtBytes(r.copied_bytes)}) to ${r.destination}`);
    } catch (err) {
      toast(err.message, "err");
    }
  });

  $("git-only-attention").addEventListener("change", renderGitTable);
  $("btn-git-vault-backup").addEventListener("click", () => runJob({ action: "backup", vault_wip: true }));
  $("btn-git-push-all")?.addEventListener("click", (ev) => runGitQuickAction("push_all", "", "", ev.currentTarget));
  $("btn-git-wb-close")?.addEventListener("click", () => { $("git-workbench").hidden = true; activeGitRepo = null; });
  $("btn-git-wb-finder")?.addEventListener("click", () => activeGitRepo && runGitQuickAction("open_finder", activeGitRepo.path));
  $("btn-git-wb-term")?.addEventListener("click", () => activeGitRepo && runGitQuickAction("open_terminal", activeGitRepo.path));
  $("btn-git-wb-commit-push")?.addEventListener("click", (ev) => activeGitRepo && runGitQuickAction("commit_push", activeGitRepo.path, $("git-wb-msg").value, ev.currentTarget));
  $("btn-git-wb-commit")?.addEventListener("click", (ev) => activeGitRepo && runGitQuickAction("commit", activeGitRepo.path, $("git-wb-msg").value, ev.currentTarget));
  $("btn-git-wb-push")?.addEventListener("click", (ev) => activeGitRepo && runGitQuickAction("push", activeGitRepo.path, "", ev.currentTarget));
  $("btn-git-wb-stash")?.addEventListener("click", (ev) => activeGitRepo && runGitQuickAction("stash", activeGitRepo.path, "", ev.currentTarget));

  $("btn-clean-safe-caches")?.addEventListener("click", async (ev) => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    btn.textContent = "Cleaning caches...";
    const safeIDs = ["npm-cache", "pnpm-store", "brew-cache", "go-cache"];
    let cleaned = 0;
    for (const id of safeIDs) {
      try {
        await api("/api/bloat/clean", { method: "POST", body: { id } });
        cleaned++;
      } catch (_) {}
    }
    btn.disabled = false;
    btn.textContent = "Clean safe caches";
    toast(cleaned > 0 ? `Cleaned ${cleaned} developer cache(s)` : "No cleanable safe caches found");
    loadBloat(true);
    loadOverview(true, true);
  });

  $("btn-toggle-drive-daemon").addEventListener("click", async () => {
    const installed = $("btn-toggle-drive-daemon").dataset.installed === "1";
    const action = installed ? "uninstall" : "install";
    try {
      await api("/api/drives/daemon", { method: "POST", body: { action } });
      toast(installed ? "StartOnMount daemon uninstalled" : "StartOnMount daemon installed & active");
      loadDrives(true);
    } catch (err) {
      toast("Daemon error: " + err.message, "err");
    }
  });
  $("btn-cloud-save").addEventListener("click", async () => {
    try {
      await api("/api/cloud", {
        method: "POST",
        body: {
          enabled: $("cloud-enabled").checked,
          preset: $("cloud-preset").value,
          bucket: $("cloud-bucket").value.trim(),
          region: $("cloud-region").value.trim(),
          endpoint: $("cloud-endpoint").value.trim(),
          prefix: $("cloud-prefix").value.trim(),
          auto_sync: $("cloud-auto-sync").checked,
          keep_count: 10,
          sync_escrow: $("cloud-sync-escrow").checked,
          machine_prefix: $("cloud-machine-prefix").checked,
          access_key_id: $("cloud-access-key").value.trim(),
          secret_access_key: $("cloud-secret-key").value.trim()
        }
      });
      $("cloud-access-key").value = "";
      $("cloud-secret-key").value = "";
      toast("Cloud settings saved");
      loadCloudAndSchedule(true);
    } catch (err) {
      toast("Cloud save error: " + err.message, "err");
    }
  });
  $("btn-cloud-test").addEventListener("click", async () => {
    try {
      const r = await api("/api/cloud/test", { method: "POST" });
      toast(`Connected to ${r.provider} (${r.bucket})`);
    } catch (err) {
      toast("Connection test failed: " + err.message, "err");
    }
  });
  $("btn-cloud-sync-now").addEventListener("click", async () => {
    try {
      const r = await api("/api/cloud/sync", { method: "POST" });
      setDrawerOpen(true);
      $("terminal-output").textContent = "";
      $("job-status-dot").className = "status-dot running";
      streamJobByID(r.job_id, r.title, () => loadCloudAndSchedule(true));
    } catch (err) {
      toast("Cloud sync error: " + err.message, "err");
    }
  });
  $("btn-sched-save").addEventListener("click", async () => {
    try {
      await api("/api/schedule", {
        method: "POST",
        body: {
          enabled: $("sched-enabled").checked,
          interval: $("sched-interval").value,
          min_battery_percent: parseInt($("sched-min-batt").value, 10) || 30,
          skip_on_low_power: $("sched-skip-low-power").checked,
          vault_wip: true,
          auto_cloud_sync: $("sched-auto-cloud").checked
        }
      });
      toast("Schedule updated");
      loadCloudAndSchedule(true);
    } catch (err) {
      toast("Schedule error: " + err.message, "err");
    }
  });

  $("btn-sync-all-drives").addEventListener("click", () => runJob({ action: "drive-sync", verify: true }, () => loadDrives(true)));
  $("btn-register-drive").addEventListener("click", () => {
    const p = $("drive-custom-path").value.trim();
    if (!p) return toast("Enter a mount path like /Volumes/MySSD", "err");
    registerDrivePath(p);
  });

  $("btn-save-escrow").addEventListener("click", async () => {
    const p1 = $("escrow-pass1").value;
    const p2 = $("escrow-pass2").value;
    if (p1.length < 6) return toast("Passphrase must be at least 6 characters", "err");
    if (p1 !== p2) return toast("Passphrases do not match", "err");
    try {
      await api("/api/key/escrow", { method: "POST", body: { passphrase: p1 } });
      $("escrow-pass1").value = "";
      $("escrow-pass2").value = "";
      toast("Passphrase escrow saved (stash-key.age)!");
      loadKey(true);
      loadOverview(true, true);
    } catch (err) {
      toast(err.message, "err");
    }
  });

  $("btn-toggle-secret-qr").addEventListener("click", () => {
    secretQRVisible = !secretQRVisible;
    loadQR(secretQRVisible);
  });
  $("btn-print-qr").addEventListener("click", () => window.print());
  $("btn-refresh-finish").addEventListener("click", () => loadFinish(true));

  $("btn-clean-logs").addEventListener("click", async () => {
    const r = await api("/api/logs/clean", { method: "POST" });
    toast(`Cleaned ${r.removed} debug log(s)`);
    loadLogs(true);
  });
  $("btn-copy-log").addEventListener("click", () => {
    navigator.clipboard?.writeText(activeLogContent);
    toast("Copied sanitized debug log to clipboard!");
  });

  // Wire new flagship UX actions
  $("btn-autopilot-run")?.addEventListener("click", runAutopilot);
  $("btn-drift-backup")?.addEventListener("click", () => runJob({ action: "backup", vault_wip: true }));
  $("cloud-machine-select")?.addEventListener("change", loadCloudBackups);

  async function enableTouchIDSudo(ev) {
    const btn = ev.currentTarget;
    const orig = btn.textContent;
    btn.disabled = true;
    btn.textContent = "Authorizing...";
    try {
      const r = await api("/api/system/touchid-sudo", { method: "POST" });
      toast(r.already_enabled ? "Touch ID for sudo is already enabled" : "Touch ID for sudo enabled");
      loadFinish(true, true);
    } catch (err) {
      toast(err.message, "err");
    } finally {
      btn.disabled = false;
      btn.textContent = orig;
    }
  }
  $("btn-enable-touchid-sudo")?.addEventListener("click", enableTouchIDSudo);
  $("btn-sys-touchid")?.addEventListener("click", enableTouchIDSudo);

  $("btn-scope-save")?.addEventListener("click", async () => {
    const splitCSV = (v) => v.split(",").map((s) => s.trim()).filter(Boolean);
    try {
      await api("/api/config/scope", {
        method: "POST",
        body: {
          keep_count: parseInt($("scope-keep-count").value, 10) || 5,
          auto_cleanup: $("scope-auto-cleanup").checked,
          macos_defaults: $("scope-macos-defaults").checked,
          dev_configs: $("scope-dev-configs").checked,
          browsers: $("scope-browsers").checked,
          secret_dirs: splitCSV($("scope-secret-dirs").value),
          git_search_dirs: splitCSV($("scope-git-dirs").value),
          additional_dotfiles: splitCSV($("scope-extra-dotfiles").value)
        }
      });
      toast("Backup scope saved to ~/.stash.yaml");
      loadOverview(true, true);
    } catch (err) {
      toast("Scope save failed: " + err.message, "err");
    }
  });

  // Global Cmd+K Command Palette
  const CMDK_ITEMS = [
    { title: "Make Mac Wipe-Safe (Autopilot)", cat: "Action", run: () => runAutopilot() },
    { title: "Back Up Now (+ Git WIP)", cat: "Action", run: () => runJob({ action: "backup", vault_wip: true }) },
    { title: "Verify Latest Backup", cat: "Action", run: () => runJob({ action: "verify", backup: "1" }) },
    { title: "Sync Backups to Cloud", cat: "Cloud", run: () => runJob({ action: "cloud-sync" }) },
    { title: "Push All Unpushed Git Repos", cat: "Git", run: () => { switchTab("git"); runGitQuickAction("push_all", ""); } },
    { title: "Clean Safe Dev Caches (npm, pnpm, brew, go)", cat: "Disk", run: () => { switchTab("bloat"); setTimeout(() => $("btn-clean-safe-caches")?.click(), 120); } },
    { title: "Clean npm Cache", cat: "Disk", run: async () => { try { await api("/api/bloat/clean", { method: "POST", body: { id: "npm-cache" } }); toast("Cleaned npm cache"); loadBloat(true, true); } catch (e) { toast(e.message, "err"); } } },
    { title: "Enable Touch ID for sudo", cat: "macOS", run: () => $("btn-sys-touchid")?.click() },
    { title: "Configure iCloud Drive Auto-Backup", cat: "Cloud", run: () => { switchTab("cloud"); selectCloudPreset("icloud", true); } },
    { title: "Go to Overview", cat: "Tab", run: () => switchTab("overview") },
    { title: "Go to Backups & Restore", cat: "Tab", run: () => switchTab("backups") },
    { title: "Go to Disk Space", cat: "Tab", run: () => switchTab("bloat") },
    { title: "Go to Git Repos", cat: "Tab", run: () => switchTab("git") },
    { title: "Go to Cloud & Schedule", cat: "Tab", run: () => switchTab("cloud") },
    { title: "Go to External Drives", cat: "Tab", run: () => switchTab("drives") },
    { title: "Go to Recovery Key", cat: "Tab", run: () => switchTab("key") },
    { title: "Go to After Restore", cat: "Tab", run: () => switchTab("finish") },
    { title: "Go to Settings & Backup Scope", cat: "Tab", run: () => switchTab("settings") },
    { title: "Go to Logs", cat: "Tab", run: () => switchTab("logs") },
    { title: "Switch Theme: Light (Bone)", cat: "Theme", run: () => applyTheme("light") },
    { title: "Switch Theme: Dark (Obsidian)", cat: "Theme", run: () => applyTheme("dark") },
    { title: "Switch Theme: Dusk (Slate & Periwinkle)", cat: "Theme", run: () => applyTheme("dusk") },
    { title: "Switch Theme: Auto (Follow macOS)", cat: "Theme", run: () => applyTheme("auto") }
  ];

  let cmdkFiltered = CMDK_ITEMS;
  let cmdkIdx = 0;

  function openCmdK() {
    const bd = $("cmdk-backdrop");
    if (!bd) return;
    bd.hidden = false;
    const inp = $("cmdk-input");
    inp.value = "";
    cmdkIdx = 0;
    renderCmdK("");
    setTimeout(() => inp.focus(), 20);
  }
  function closeCmdK() {
    const bd = $("cmdk-backdrop");
    if (bd) bd.hidden = true;
  }
  function renderCmdK(q) {
    const needle = q.trim().toLowerCase();
    cmdkFiltered = needle
      ? CMDK_ITEMS.filter((it) => it.title.toLowerCase().includes(needle) || it.cat.toLowerCase().includes(needle))
      : CMDK_ITEMS;
    if (cmdkIdx >= cmdkFiltered.length) cmdkIdx = 0;
    const list = $("cmdk-list");
    list.innerHTML = "";
    cmdkFiltered.forEach((it, idx) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "cmdk-item" + (idx === cmdkIdx ? " active" : "");
      btn.innerHTML = `<span>${esc(it.title)}</span><span class="cmdk-cat">${esc(it.cat)}</span>`;
      btn.addEventListener("click", () => { closeCmdK(); it.run(); });
      list.appendChild(btn);
    });
  }
  $("btn-cmdk")?.addEventListener("click", openCmdK);
  $("cmdk-backdrop")?.addEventListener("click", (ev) => { if (ev.target === $("cmdk-backdrop")) closeCmdK(); });
  $("cmdk-input")?.addEventListener("input", (ev) => { cmdkIdx = 0; renderCmdK(ev.target.value); });
  document.addEventListener("keydown", (ev) => {
    if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === "k") {
      ev.preventDefault();
      if ($("cmdk-backdrop")?.hidden) openCmdK();
      else closeCmdK();
      return;
    }
    if (!$("cmdk-backdrop")?.hidden) {
      if (ev.key === "Escape") { closeCmdK(); }
      else if (ev.key === "ArrowDown") { ev.preventDefault(); cmdkIdx = (cmdkIdx + 1) % Math.max(cmdkFiltered.length, 1); renderCmdK($("cmdk-input").value); }
      else if (ev.key === "ArrowUp") { ev.preventDefault(); cmdkIdx = (cmdkIdx - 1 + Math.max(cmdkFiltered.length, 1)) % Math.max(cmdkFiltered.length, 1); renderCmdK($("cmdk-input").value); }
      else if (ev.key === "Enter" && cmdkFiltered[cmdkIdx]) { ev.preventDefault(); const it = cmdkFiltered[cmdkIdx]; closeCmdK(); it.run(); }
    }
  });

  // Native macOS Menu Bar NSPopover mode (?popover=1)
  function postToHost(msg) {
    try {
      window.webkit?.messageHandlers?.stashHost?.postMessage(msg);
    } catch (_) {}
  }

  async function refreshPopover() {
    try {
      const d = await api("/api/overview");
      const score = Math.max(0, Math.min(100, d.readiness_score || 0));
      const circ = 150.8;
      const ring = $("pop-ring-fg");
      if (ring) {
        ring.style.strokeDashoffset = (circ * (1 - score / 100)).toFixed(1);
        ring.style.stroke = score >= 90 ? "var(--ok)" : score >= 65 ? "var(--warn)" : "var(--danger)";
      }
      $("pop-score").textContent = score + "%";
      $("pop-headline").textContent = score >= 90 ? "Safe to switch Macs" : score >= 65 ? "Almost ready" : "Attention needed";
      $("pop-sub").textContent = d.latest_backup ? `Last backup ${d.latest_backup.age}` : "No backup created yet";
      $("pop-host").textContent = d.hostname || "Stash";
      $("pop-cloud-meta").textContent = d.cloud_enabled ? (d.cloud_preset === "icloud" ? "iCloud" : "Cloud") : "Set up";
    } catch (_) {}
  }
  window.stashRefreshPopover = refreshPopover;

  if (IS_POPOVER) {
    document.body.classList.add("popover-mode");
    refreshPopover();
    document.querySelectorAll("[data-pop-action]").forEach((btn) => {
      btn.addEventListener("click", () => postToHost({ cmd: "action", action: btn.dataset.popAction }));
    });
    document.querySelectorAll("[data-pop-open]").forEach((btn) => {
      btn.addEventListener("click", () => postToHost({ cmd: "open", tab: btn.dataset.popOpen }));
    });
    $("pop-quit-btn")?.addEventListener("click", () => postToHost({ cmd: "quit" }));
  } else {
    loadOverview(false).then(() => {
      loadDrift(false);
      checkUpdates();
      prefetchAllTabsInBackground();
    });
  }
})();
