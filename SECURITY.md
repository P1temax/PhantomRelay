# Security Policy

## Scope & Intended Use

PhantomRelay is designed exclusively for **authorized red-team exercises, penetration testing with explicit written consent, and legitimate network research**. Users are responsible for complying with applicable laws and cloud provider terms of service.

## Credential Safety

- Cloud credentials (`AccessKeyId` / `SecretKey`) are encrypted locally at rest using **AES-256-GCM** inside `~/.phantomrelay/phantomrelay.db`.
- **Never commit** `.db` files, `.env` files, or cloud API keys to pull requests or issue logs.
- Use least-privilege sub-accounts (IAM / CAM / RAM) and enable **Gateway Token Auth** whenever binding the mixed proxy to `0.0.0.0`.

## Reporting a Vulnerability

If you discover a security vulnerability in PhantomRelay (such as credential leakage, local API/CSRF bypass, or TUN route/privilege escalation bugs):

1. **Do not open a public GitHub issue** with exploit details.
2. Please use **GitHub Private Vulnerability Reporting** (Security Advisories) in this repository to submit details privately.
3. Include affected versions, reproduction steps, and suggested remediation if available.

We aim to acknowledge reports within 72 hours and coordinate a fix before public disclosure.
