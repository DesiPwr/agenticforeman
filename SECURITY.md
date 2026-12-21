# Security policy

## Reporting a vulnerability

Please do not open a public issue for a security problem. Report it privately through GitHub:
on this repository's **Security** tab, choose **Report a vulnerability**.

Say what is affected, how to reproduce it, and what an attacker could do with it. You will get a
reply within a week. Fixes are released as a new tagged version, and the advisory credits you
unless you ask otherwise.

## Supported versions

Only the newest release gets security fixes. `afm self-update` installs it.

## How afm handles credentials

afm uses your own `gh` and `claude` logins and never reads, copies or forwards them. Its local API
listens on loopback only and answers only calls carrying the token in `~/.afm/api.token`.
