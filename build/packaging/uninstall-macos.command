#!/bin/bash
# Deliberately leave application data, plugins, downloads and checkpoints alone.
set -eu
resources=$(cd -P "$(dirname "$0")" && pwd)
app=${resources%/Contents/Resources}
case "$app" in
    /Applications/DownPlusDev/DownPlus.app) expected=com.downplus.desktop.dev ;;
    /Applications/DownPlus.app) expected=com.downplus.desktop ;;
    *) printf '%s\n' 'Not an installed copy. Move this app bundle to the Trash manually.' >&2; exit 1 ;;
esac
if [[ ! -d $app || -L $app || -L $app/Contents || -L $app/Contents/Info.plist ||
      $(/usr/bin/plutil -extract CFBundleIdentifier raw "$app/Contents/Info.plist") != "$expected" ]]; then
    printf '%s\n' 'The bundle identity does not match its installation path.' >&2
    exit 1
fi
/usr/bin/osascript - "$app" "$expected" <<'APPLESCRIPT'
use framework "AppKit"
use scripting additions
on run argv
    set appPath to item 1 of argv
    set bundleID to item 2 of argv
    set activeApps to current application's NSRunningApplication's runningApplicationsWithBundleIdentifier:bundleID
    if (activeApps's |count|() as integer) > 0 then
        display dialog "Quit DownPlus before uninstalling it." buttons {"OK"} default button "OK"
        return
    end if
    display dialog ("Move " & appPath & " to the Trash? Downloads and application data will be kept.") buttons {"Cancel", "Move to Trash"} default button "Cancel" cancel button "Cancel" with icon caution
    set targetApp to POSIX file appPath as alias
    tell application "Finder" to delete targetApp
end run
APPLESCRIPT
