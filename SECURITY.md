# Security

> 🇩🇪 Deutsche Fassung: [SECURITY_de.md](SECURITY_de.md)

## Supported versions

Security fixes are provided for the latest version.

## Reporting a vulnerability

Please do not report security vulnerabilities as a public issue. Use GitHub's
private reporting: in the repository under **Security**, the button
[**Report a vulnerability**](https://github.com/the78mole/ClawDiggerTunnelVision/security/advisories/new).

Helpful are the version of ClawDiggerTunnelVision, the operating system and a description of
how to trigger the problem.

ClawDiggerTunnelVision is a spare-time project. An answer comes as soon as possible; there
is no fixed deadline.

## Scope

The service holds an API key and the private key of a GitHub App, and it reads
code from strangers. It writes into pull requests, and with an optional right it could
also write code. Relevant are mainly:

- ways for the content of a pull request to run code, to reach a key or to
  steer the review,
- reviews that can be triggered without permission,
- problems in the publication (releases, project page, workflows).
