# Security

Report vulnerabilities through [GitHub's private vulnerability reporting](https://github.com/GillMacedo/nonrootgap/security/advisories/new), not in a public issue.

`nonrootgap` only reads the files you pass it. It doesn't run your code, build images, connect to a cluster or registry, or write files. Image names, user names and file paths appear in its output, so check them before sharing a report.

A missed or wrong finding is a normal bug. If `nonrootgap` writes a file, opens a network connection, or reports a clean result for input it couldn't read, report it privately. `nonrootgap` is a diagnostic aid and doesn't enforce anything.
