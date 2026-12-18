---
name: offline-analysis
description: Analyze supplied logs and captures using the operator-selected evidence workspace.
---

# Offline evidence analysis

Work within the operator's stated scope. Inputs are in `/evidence`; write reports to `/work` and use `/tmp` for scratch files. Start with the narrowest command that can answer the question. Prefer an existing tool to reimplementing its parser. When present, `nest list` distinguishes installed tools from repository packages and tools featured in other images. Availability varies; use `command -v` to check a local executable. Work with the installed software.

| Tool | When to choose it | Example |
| --- | --- | --- |
| sha256sum | Integrity: identify an input by its bytes | `sha256sum /evidence/sample.log` |
| grep | Text logs: find a fixed event string with line numbers | `grep -nFm 10 'timeout' /evidence/sample.log` |
| jq | JSON records: extract only the fields needed | `jq -r '.events[] | [.time,.type] | @tsv' /evidence/events.json` |
| tshark | Saved packet captures: display selected fields | `tshark -r /evidence/sample.pcap -c 10 -T fields -e frame.number -e frame.len` |

For each completed stage report its objective, evidence reference, result and uncertainty. Distinguish an empty result from an unavailable tool or failed command. Keep bulk output in scratch files and cite the input and reproducible command in your report.
