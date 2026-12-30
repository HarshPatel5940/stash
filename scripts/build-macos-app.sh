#!/usr/bin/env bash
set -euo pipefail

# Build a macOS Stash.app bundle (and optionally a .dmg + .app.zip).
# Usage:
#   scripts/build-macos-app.sh                 # Native arch Stash.app in dist/
#   scripts/build-macos-app.sh --universal     # Universal (arm64 + amd64) Stash.app
#   scripts/build-macos-app.sh --universal --dmg --version 2.2.0

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

UNIVERSAL=0
MAKE_DMG=0
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' || echo '0.0.0-dev')}"
BUILD_TIME="$(date -u '+%Y-%m-%d_%H:%M:%S')"
OUT_DIR="${OUT_DIR:-dist}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --universal) UNIVERSAL=1; shift ;;
    --dmg) MAKE_DMG=1; shift ;;
    --version) VERSION="${2#v}"; shift 2 ;;
    --out-dir) OUT_DIR="$2"; shift 2 ;;
    *) echo "Unknown flag: $1" >&2; exit 1 ;;
  esac
done

APP_BUNDLE="${OUT_DIR}/Stash.app"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/stash-app-build.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT

mkdir -p "$OUT_DIR"
rm -rf "$APP_BUNDLE"
mkdir -p \
  "${APP_BUNDLE}/Contents/MacOS" \
  "${APP_BUNDLE}/Contents/Resources/bin"

CLI_LDFLAGS="-s -w -X main.Version=${VERSION} -X main.BuildTime=${BUILD_TIME}"
GUI_LDFLAGS="-s -w -X main.Version=${VERSION} -X main.BuildTime=${BUILD_TIME}"

echo "==> Building Stash v${VERSION} (universal=${UNIVERSAL})"

if [[ "$UNIVERSAL" -eq 1 ]]; then
  echo "  -> Building CLI (arm64 + amd64, CGO_ENABLED=0)..."
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$CLI_LDFLAGS" -o "${WORK_DIR}/stash-arm64" .
  CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags "$CLI_LDFLAGS" -o "${WORK_DIR}/stash-amd64" .
  lipo -create -output "${APP_BUNDLE}/Contents/Resources/bin/stash" "${WORK_DIR}/stash-arm64" "${WORK_DIR}/stash-amd64"

  echo "  -> Building GUI (arm64 + amd64, CGO_ENABLED=1)..."
  CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 CGO_CFLAGS="-arch arm64" CGO_LDFLAGS="-arch arm64" go build -ldflags "$GUI_LDFLAGS" -o "${WORK_DIR}/Stash-arm64" ./cmd/stash-app
  CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 CGO_CFLAGS="-arch x86_64" CGO_LDFLAGS="-arch x86_64" go build -ldflags "$GUI_LDFLAGS" -o "${WORK_DIR}/Stash-amd64" ./cmd/stash-app
  lipo -create -output "${APP_BUNDLE}/Contents/MacOS/Stash" "${WORK_DIR}/Stash-arm64" "${WORK_DIR}/Stash-amd64"
else
  echo "  -> Building native CLI (CGO_ENABLED=0)..."
  CGO_ENABLED=0 go build -ldflags "$CLI_LDFLAGS" -o "${APP_BUNDLE}/Contents/Resources/bin/stash" .

  echo "  -> Building native GUI (CGO_ENABLED=1)..."
  CGO_ENABLED=1 go build -ldflags "$GUI_LDFLAGS" -o "${APP_BUNDLE}/Contents/MacOS/Stash" ./cmd/stash-app
fi

chmod +x "${APP_BUNDLE}/Contents/MacOS/Stash" "${APP_BUNDLE}/Contents/Resources/bin/stash"

# Render Info.plist
sed "s/__VERSION__/${VERSION}/g" assets/app/Info.plist.tmpl > "${APP_BUNDLE}/Contents/Info.plist"

# Build AppIcon.icns from assets/app/icon.png if iconutil + sips are available
if [[ -f "assets/app/icon.png" ]] && command -v sips >/dev/null 2>&1 && command -v iconutil >/dev/null 2>&1; then
  ICONSET="${WORK_DIR}/AppIcon.iconset"
  mkdir -p "$ICONSET"
  for sz in 16 32 128 256 512; do
    sips -z "$sz" "$sz" assets/app/icon.png --out "${ICONSET}/icon_${sz}x${sz}.png" >/dev/null
    sz2=$((sz * 2))
    sips -z "$sz2" "$sz2" assets/app/icon.png --out "${ICONSET}/icon_${sz}x${sz}@2x.png" >/dev/null
  done
  iconutil -c icns "$ICONSET" -o "${APP_BUNDLE}/Contents/Resources/AppIcon.icns"
fi

# Code signing (Developer ID if configured, otherwise ad-hoc)
SIGN_IDENTITY="${APPLE_DEVELOPER_ID:--}"
echo "==> Signing ${APP_BUNDLE} (identity=${SIGN_IDENTITY})"
if [[ "$SIGN_IDENTITY" != "-" ]]; then
  codesign --force --deep --options runtime --timestamp --sign "$SIGN_IDENTITY" "${APP_BUNDLE}/Contents/Resources/bin/stash"
  codesign --force --deep --options runtime --timestamp --sign "$SIGN_IDENTITY" "$APP_BUNDLE"
else
  codesign --force --deep --sign - "$APP_BUNDLE"
fi

echo "✓ Built ${APP_BUNDLE}"

if [[ "$MAKE_DMG" -eq 1 ]]; then
  ARCH_LABEL="universal"
  if [[ "$UNIVERSAL" -eq 0 ]]; then
    ARCH_LABEL="$(uname -m)"
  fi
  DMG_NAME="Stash_${VERSION}_darwin_${ARCH_LABEL}.dmg"
  ZIP_NAME="Stash_${VERSION}_darwin_${ARCH_LABEL}.app.zip"
  DMG_PATH="${OUT_DIR}/${DMG_NAME}"
  ZIP_PATH="${OUT_DIR}/${ZIP_NAME}"

  echo "==> Packaging ${ZIP_PATH} and ${DMG_PATH}"
  rm -f "$DMG_PATH" "$ZIP_PATH"
  ditto -c -k --sequesterRsrc --keepParent "$APP_BUNDLE" "$ZIP_PATH"

  DMG_STAGE="${WORK_DIR}/dmg-stage"
  mkdir -p "$DMG_STAGE"
  cp -R "$APP_BUNDLE" "${DMG_STAGE}/Stash.app"
  ln -s /Applications "${DMG_STAGE}/Applications"

  hdiutil create -volname "Stash ${VERSION}" -srcfolder "$DMG_STAGE" -ov -format UDZO "$DMG_PATH" >/dev/null

  if [[ "$SIGN_IDENTITY" != "-" ]]; then
    codesign --force --timestamp --sign "$SIGN_IDENTITY" "$DMG_PATH"
    if [[ -n "${APPLE_NOTARY_KEYCHAIN_PROFILE:-}" ]]; then
      echo "==> Notarizing ${DMG_PATH}"
      xcrun notarytool submit "$DMG_PATH" --keychain-profile "$APPLE_NOTARY_KEYCHAIN_PROFILE" --wait
      xcrun stapler staple "$DMG_PATH"
    fi
  fi

  (cd "$OUT_DIR" && shasum -a 256 "$DMG_NAME" "$ZIP_NAME" > "Stash_${VERSION}_macos_app_checksums.txt")
  echo "✓ Packaged ${DMG_PATH} and ${ZIP_PATH}"
fi
