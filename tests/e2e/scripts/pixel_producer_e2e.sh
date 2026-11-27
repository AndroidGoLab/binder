#!/bin/bash
# Host-side Producer E2E (WIP, verification only) on Pixel 8 Pro: pushes the
# example builds from ~/tmp/e2ep/bin and compares settings_get, audio_ports,
# audio_device_ports, power_stats, an app-ops probe and termux_api_broadcast
# with dumpsys/settings. Run under the device locks.
S=37261FDJG00163; A="adb -s $S"; D=/data/local/tmp/e2ep
set -x
$A shell mkdir -p $D
for b in ~/tmp/e2ep/bin/*; do $A push "$b" $D/ >/dev/null; done
$A shell chmod 755 $D/*
date -u +%FT%TZ
# settings_get
$A shell $D/settings_get system screen_off_timeout; echo rc=$?
$A shell settings get system screen_off_timeout
$A shell $D/settings_get system e2ep_no_such_key_zz; echo rc=$?
# audio_ports (role NONE = SOURCE|SINK, one call)
$A shell $D/audio_ports -role 0; echo rc=$?
$A shell dumpsys media.audio_policy > ~/tmp/e2ep/ds.txt
grep -oE "^\s*[0-9]+\. Port ID: [0-9]+; (\"[^\"]*\"; )?\{" ~/tmp/e2ep/ds.txt | grep -oE "Port ID: [0-9]+" | sort -u
# audio_device_ports
$A shell $D/audio_device_ports > ~/tmp/e2ep/adp.txt; echo rc=$?
cat ~/tmp/e2ep/adp.txt
~/tmp/names/check.sh ~/tmp/e2ep/adp.txt ~/tmp/e2ep/ds.txt
# power_stats as root
$A shell su 0 $D/power_stats > ~/tmp/e2ep/ps.txt; echo rc=$?
head -5 ~/tmp/e2ep/ps.txt; wc -l < ~/tmp/e2ep/ps.txt
# appops probe
$A shell $D/appops; echo rc=$?
# Termux:API as com.termux
$A shell "run-as com.termux sh -c 'cp $D/g11 ./g11e && chmod 700 ./g11e && ./g11e -method BatteryStatus; echo rc=\$?; ./g11e -method MediaScanner -verbose -esa paths=/sdcard/Download/e2e-a.txt,/sdcard/Download/ü.txt,/sdcard/Download/日本.txt; echo rc=\$?; rm -f ./g11e'"
$A shell rm -rf $D
$A shell ls $D 2>&1
date -u +%FT%TZ
