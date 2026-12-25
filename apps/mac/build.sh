#!/bin/bash
# Builds a universal, ad-hoc signed BackTrackarr.app with Xcode's command line tools.
#
#   SERVER_URL=https://backtrackarr.example.com OUT="$HOME/Applications/BackTrackarr.app" ./build.sh
#
# SERVER_URL is optional: without it the app asks on first launch.
# Build to a local folder (not OneDrive or iCloud Drive) if you want the
# widgets: sync services break the signature macOS checks before loading them.
set -euo pipefail
cd "$(dirname "$0")"

OUT="${OUT:-$PWD/build/BackTrackarr.app}"
case "$OUT" in *.app) ;; *) echo "OUT must end in .app" >&2; exit 1 ;; esac

# The "What's new" card must describe this version.
VERSIONS="$(sed -n 's/.*CFBundleShortVersionString<\/key><string>\([^<]*\)<.*/\1/p' build.sh | sort -u)"
NEWS="$(sed -n 's/.*Release(version: "\([^"]*\)".*/\1/p' WhatsNew.swift | head -1)"
if [ "$VERSIONS" != "$NEWS" ]; then
  echo "WhatsNew.swift starts at ${NEWS:-nothing}, but this is $VERSIONS: say what's new in it first" >&2
  exit 1
fi

WORK="$(mktemp -d)"
trap 'rm -rf -- "$WORK"' EXIT
APP="$WORK/BackTrackarr.app"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"

# Compile a private copy: file-sync tools can touch the originals mid-build.
mkdir -p "$WORK/src"
cp ./*.swift "$WORK/src/"
SOURCES=("$WORK"/src/*.swift)
PIDS=()
for arch in arm64 x86_64; do # both at once
  swiftc -O -swift-version 5 -target "$arch-apple-macos12" \
    -framework Cocoa -framework WebKit -framework SwiftUI -framework UserNotifications -framework WidgetKit \
    "${SOURCES[@]}" -o "$WORK/app-$arch" &
  PIDS+=($!)
done
for pid in "${PIDS[@]}"; do wait "$pid"; done # a failed one stops the build
lipo -create "$WORK/app-arm64" "$WORK/app-x86_64" -output "$APP/Contents/MacOS/BackTrackarr"

# The desktop and Notification Center widgets: a WidgetKit app extension in
# Contents/PlugIns. WidgetKit's SwiftUI API needs macOS 14, so the widgets
# appear there and later; the app itself still runs on macOS 12.
# Set NO_WIDGETS=1 to build without them.
APPEX=""
if [ -z "${NO_WIDGETS:-}" ]; then
  APPEX="$APP/Contents/PlugIns/BackTrackarrWidgets.appex"
  mkdir -p "$APPEX/Contents/MacOS" "$WORK/widget"
  cp ./widget/*.swift ./Shared.swift "$WORK/widget/"
  # An extension starts at NSExtensionMain, which sets it up and then runs the
  # widgets. Xcode sees to that by itself; without it macOS 27.3 stops the
  # widget the moment it starts.
  for arch in arm64 x86_64; do
    swiftc -O -swift-version 5 -parse-as-library -application-extension -target "$arch-apple-macos14" \
      -Xlinker -e -Xlinker _NSExtensionMain \
      -framework SwiftUI -framework WidgetKit \
      "$WORK"/widget/*.swift -o "$WORK/widget-$arch"
  done
  lipo -create "$WORK/widget-arm64" "$WORK/widget-x86_64" -output "$APPEX/Contents/MacOS/BackTrackarrWidgets"
  cat > "$APPEX/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>BackTrackarrWidgets</string>
  <key>CFBundleDisplayName</key><string>BackTrackarr</string>
  <key>CFBundleIdentifier</key><string>com.drseussfreak.backtrackarr.widgets</string>
  <key>CFBundleExecutable</key><string>BackTrackarrWidgets</string>
  <key>CFBundlePackageType</key><string>XPC!</string>
  <key>CFBundleShortVersionString</key><string>2.4</string>
  <key>CFBundleVersion</key><string>6</string>
  <key>LSMinimumSystemVersion</key><string>14.0</string>
  <key>NSExtension</key><dict>
    <key>NSExtensionPointIdentifier</key><string>com.apple.widgetkit-extension</string>
  </dict>
</dict></plist>
PLIST
  # Widgets must be sandboxed. This one may only read the folder where the
  # app saves its snapshot; it has no network access and no sign-in.
  cat > "$WORK/widgets.entitlements" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>com.apple.security.app-sandbox</key><true/>
  <key>com.apple.security.temporary-exception.files.home-relative-path.read-only</key>
  <array><string>/Library/Application Support/BackTrackarr/</string></array>
</dict></plist>
PLIST
fi

LOGO="../../internal/web/static/logo-512.png"
ICONS="$WORK/AppIcon.iconset"
mkdir -p "$ICONS"
for size in 16 32 128 256; do
  sips -z "$size" "$size" "$LOGO" --out "$ICONS/icon_${size}x${size}.png" >/dev/null
  double=$((size * 2))
  sips -z "$double" "$double" "$LOGO" --out "$ICONS/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$ICONS" -o "$APP/Contents/Resources/AppIcon.icns"

cat > "$APP/Contents/Info.plist" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>BackTrackarr</string>
  <key>CFBundleDisplayName</key><string>BackTrackarr</string>
  <key>CFBundleIdentifier</key><string>com.drseussfreak.backtrackarr</string>
  <key>CFBundleExecutable</key><string>BackTrackarr</string>
  <key>CFBundleIconFile</key><string>AppIcon</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>2.4</string>
  <key>CFBundleVersion</key><string>6</string>
  <key>CFBundleURLTypes</key><array><dict>
    <key>CFBundleURLName</key><string>com.drseussfreak.backtrackarr</string>
    <key>CFBundleURLSchemes</key><array><string>backtrackarr</string></array>
  </dict></array>
  <key>LSMinimumSystemVersion</key><string>12.0</string>
  <key>LSApplicationCategoryType</key><string>public.app-category.entertainment</string>
  <key>NSHighResolutionCapable</key><true/>
  <key>NSAppTransportSecurity</key><dict><key>NSAllowsArbitraryLoads</key><true/></dict>
</dict></plist>
EOF
if [ -n "${SERVER_URL:-}" ]; then
  plutil -insert BTDefaultServer -string "$SERVER_URL" "$APP/Contents/Info.plist"
fi

# Sign inside out: --deep would re-sign the widget without its entitlements.
if [ -n "$APPEX" ]; then
  codesign --force --sign - --entitlements "$WORK/widgets.entitlements" "$APPEX"
fi
codesign --force --sign - "$APP"
codesign --verify --deep --strict "$APP"
mkdir -p "$(dirname "$OUT")"
rm -rf -- "$OUT"
ditto "$APP" "$OUT"
echo "Built $OUT"
# Cloud-synced folders (OneDrive, iCloud Drive, Dropbox) add file attributes
# that break the signature. The app still opens, but macOS won't load the
# widgets from a bundle that fails this check.
if ! codesign --verify --deep --strict "$OUT" 2>/dev/null; then
  echo "Note: the copy at $OUT no longer passes its signature check, probably because a" >&2
  echo "file-sync service changed it. For the widgets, build to a local folder, e.g.:" >&2
  echo "  OUT=\"\$HOME/Applications/BackTrackarr.app\" ./build.sh" >&2
fi
