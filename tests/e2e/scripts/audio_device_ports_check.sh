#!/bin/bash
# Host-side check (not library code): compares examples/audio_device_ports
# output with `dumpsys media.audio_policy` captured from the same device,
# port by port; each "Port ID: N; ..." line must equal its dumpsys line.
# usage: audio_device_ports_check.sh <audio_device_ports output> <dumpsys output>
out=$1 ds=$2; fail=0; n=0
while IFS= read -r l; do
  line=${l% role=*}; n=$((n+1))
  if grep -qF -- "$line" "$ds" && grep -E "^\s*([0-9]+\.\s+)?${line%%;*};" "$ds" | sed -E 's/^\s*([0-9]+\.\s+)?//' | sort -u | grep -qxF -- "$line"; then echo "OK   $line"; else echo "FAIL $line"; fail=1; fi
done < "$out"
echo "ports=$n fail=$fail"; exit $fail
