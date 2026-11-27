#!/bin/bash
# Host-side device run (WIP, verification only): pushes examples/nil_array_probe,
# examples/settings_get and examples/termux_api_broadcast builds from
# ~/tmp/s11probe/bin (named s11probe, settings_get, g11) and runs them as shell
# and as com.termux. Run under the device locks.
S=37261FDJG00163; A="adb -s $S"; D=/data/local/tmp/s11
set -x
date -u +%FT%TZ
$A shell mkdir -p $D
for b in ~/tmp/s11probe/bin/*; do $A push "$b" $D/ >/dev/null; done
$A shell chmod 755 $D/*
$A shell $D/s11probe; echo rc=$?
$A shell $D/settings_get system screen_off_timeout; echo rc=$?
$A shell settings get system screen_off_timeout
$A shell $D/settings_get system s11_no_such_key_zz; echo rc=$?
$A shell $D/g11 -method BatteryStatus; echo shell-rc=$?
$A shell "run-as com.termux sh -c 'cp $D/g11 ./g11e && chmod 700 ./g11e && ./g11e -method BatteryStatus; echo rc=\$?; ./g11e -method MediaScanner -verbose -esa paths=/sdcard/Download/s11-a.txt,/sdcard/Download/ü.txt; echo rc=\$?; rm -f ./g11e'"
$A shell rm -rf $D
$A shell ls $D 2>&1
date -u +%FT%TZ
