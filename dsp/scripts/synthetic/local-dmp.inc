# Resolve only the local DMP for the isolated DSP test binary.
cp ../../go.mod "$tmp/paired.mod"
cp ../../go.sum "$tmp/paired.sum"
printf '\nrequire github.com/songfei1983/open-ads/dmp v0.0.0\nreplace github.com/songfei1983/open-ads/dmp => ../dmp\n' >> "$tmp/paired.mod"
