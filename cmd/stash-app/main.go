//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stddef.h>
#include <stdlib.h>

enum {
	STASH_ACTION_OPEN_OVERVIEW = 1,
	STASH_ACTION_OPEN_CLOUD    = 2,
	STASH_ACTION_OPEN_DRIVES   = 3,
	STASH_ACTION_OPEN_RESTORE  = 4,
	STASH_ACTION_BACKUP_NOW    = 5,
	STASH_ACTION_SYNC_CLOUD    = 6,
	STASH_ACTION_SYNC_DRIVES   = 7,
};

extern void stashGoMenuAction(int action);
void stash_app_run(const char *initialURL, const void *trayIconBytes, size_t trayIconLen, const void *appIconBytes, size_t appIconLen, int startInBackground);
void stash_app_update_status(const char *headline, const char *subtitle);
void stash_app_show_tab(const char *tabName);
void stash_app_trigger_js(const char *jsCode);
*/
import "C"

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"
	"unsafe"

	"github.com/harshpatel5940/stash/internal/appicon"
	"github.com/harshpatel5940/stash/internal/appstate"
	"github.com/harshpatel5940/stash/internal/dashboard"
	"github.com/harshpatel5940/stash/internal/keychain"
)

var (
	Version   = "dev"
	BuildTime = "unknown"
)

func init() {
	// AppKit / Cocoa NSApplication MUST execute on OS thread 0 (the main thread).
	runtime.LockOSThread()
}

//export stashGoMenuAction
func stashGoMenuAction(action C.int) {
	switch int(action) {
	case C.STASH_ACTION_OPEN_OVERVIEW:
		showTab("overview")
	case C.STASH_ACTION_OPEN_CLOUD:
		showTab("cloud")
	case C.STASH_ACTION_OPEN_DRIVES:
		showTab("drives")
	case C.STASH_ACTION_OPEN_RESTORE:
		showTab("backups")
	case C.STASH_ACTION_BACKUP_NOW:
		triggerJS(`window.stashRunQuickAction && window.stashRunQuickAction('backup');`)
	case C.STASH_ACTION_SYNC_CLOUD:
		triggerJS(`window.stashRunQuickAction && window.stashRunQuickAction('cloud-sync');`)
	case C.STASH_ACTION_SYNC_DRIVES:
		triggerJS(`window.stashRunQuickAction && window.stashRunQuickAction('drive-sync');`)
	}
}

func showTab(tab string) {
	cs := C.CString(tab)
	defer C.free(unsafe.Pointer(cs))
	C.stash_app_show_tab(cs)
}

func triggerJS(js string) {
	cs := C.CString(js)
	defer C.free(unsafe.Pointer(cs))
	C.stash_app_trigger_js(cs)
}

func updateMenuStatus() {
	sum := appstate.ComputeReadiness(keychain.DefaultStore())
	ch := C.CString("Stash · " + sum.Headline)
	cs := C.CString(sum.Subtitle)
	defer C.free(unsafe.Pointer(ch))
	defer C.free(unsafe.Pointer(cs))
	C.stash_app_update_status(ch, cs)
}

func main() {
	background := flag.Bool("background", false, "Start quietly in the macOS menu bar without opening the Control Center window")
	writeIcon := flag.String("write-icon", "", "Render the 1024px PNG app icon to the given path and exit")
	flag.Parse()

	if *writeIcon != "" {
		if err := os.WriteFile(*writeIcon, appicon.RenderAppIconPNG(1024), 0644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	srv, err := dashboard.NewServer(dashboard.Options{
		Port:      0, // random free localhost port
		StashBin:  appstate.ResolveStashCLI(),
		Version:   Version,
		InAppMode: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to initialize dashboard server: %v\n", err)
		os.Exit(1)
	}
	url, err := srv.Start()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to start dashboard server: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	// Refresh menu bar status right after launch and every 25s
	go func() {
		time.Sleep(400 * time.Millisecond)
		updateMenuStatus()
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for range t.C {
			updateMenuStatus()
		}
	}()

	trayPNG := appicon.RenderMenuBarTemplatePNG()
	appPNG := appicon.RenderAppIconPNG(256)

	cURL := C.CString(url)
	defer C.free(unsafe.Pointer(cURL))

	bg := C.int(0)
	if *background {
		bg = 1
	}
	C.stash_app_run(
		cURL,
		unsafe.Pointer(&trayPNG[0]), C.size_t(len(trayPNG)),
		unsafe.Pointer(&appPNG[0]), C.size_t(len(appPNG)),
		bg,
	)
}
