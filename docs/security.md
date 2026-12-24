# DarkPipe Security

This document provides a concise overview of DarkPipe's security model, threat model, container hardening, and vulnerability reporting process. For post-quantum cryptography details, see:

- [About DarkPipe's post-quantum security posture](post-quantum-security.md) (Explanation)
- [How to enable and verify post-quantum encryption](how-to/harden-post-quantum-security.md) (How-to)
- [Cryptography and TLS reference](reference/cryptography.md) (Reference)
- [ADR-0007: Post-Quantum Cryptography Posture](adr/ADR-0007-post-quantum-cryptography-posture.md) (Decision record)

## Security Model

DarkPipe's core security promise is simple: **your mailbox lives only on hardware you control.**

The cloud relay is intentionally designed as a pass-through gateway. Mail arrives, is immediately forwarded to your home device, and is not kept on the cloud relay. The one exception is the optional encrypted offline queue, on by default, which holds mail in memory while your home device is unreachable (see [Offline Queue Encryption](#offline-queue-encryption)); set `RELAY_QUEUE_ENABLED=false` and the relay holds no mail at all. The relay does handle mail in transit, so a compromised relay can read mail passing through it; see the threat model below. This architectural decision eliminates an entire class of security concerns related to third-party mail storage.

### Core Principles

1. **No persistent mail storage on cloud relay**
   - Mail is relayed immediately to home device
   - Ephemeral storage verification runs every 60 seconds
   - Optional offline queue (on by default) holds mail encrypted, in memory (see Offline Queue section)

2. **Encrypted transport at all times**
   - Internet to cloud: TLS (Let's Encrypt certificates)
   - Cloud to home: WireGuard full tunnel OR mTLS
   - Home to clients: TLS (IMAPS port 993, SMTP submission 587/STARTTLS) — clients connect directly to the home device (not via the relay's Caddy)

3. **Internal PKI for certificate management**
   - step-ca provides internal certificate authority
   - Automatic certificate rotation (configurable: 30/60/90 days)
   - No reliance on external CAs for internal communication

4. **Email authentication standards**
   - SPF (Sender Policy Framework) - authorized senders
   - DKIM (DomainKeys Identified Mail) - cryptographic signing
   - DMARC (Domain-based Message Authentication, Reporting & Conformance) - policy enforcement
   - All configured automatically by dns-setup tool

5. **Container hardening**
   - All containers run with `no-new-privileges` security option
   - Linux capabilities dropped (`cap_drop: ALL`) with selective re-add only where needed
   - Read-only root filesystems (`read_only: true`) with explicit tmpfs mounts for writable paths, except the two webmail containers
   - Container HEALTHCHECK instructions in all custom Dockerfiles
   - Podman's rootless mode provides additional security isolation by running containers without root privileges (see [Podman platform guide](../deploy/platform-guides/podman.md))

6. **PII-safe logging**
   - Email addresses are redacted in logs at default verbosity (e.g., `s***r@example.com`)
   - Tokens and credentials never appear in log output
   - Debug-level logging (with full PII) available via `RELAY_DEBUG` and `PROFILE_DEBUG` env vars

7. **TLS version enforcement**
   - All IMAP provider connections enforce TLS 1.2 minimum (`MinVersion: tls.VersionTLS12`)
   - SMTP relay enforces configurable maximum message size (default 50MB)

## Container Security Hardening

All DarkPipe Docker containers are hardened with defense-in-depth security measures.

### Linux Capabilities

All containers drop all Linux capabilities (`cap_drop: ALL`) and selectively re-add only what is required:

| Service | Capabilities Added | Justification |
|---------|-------------------|---------------|
| relay (Postfix) | NET_ADMIN, NET_BIND_SERVICE, DAC_OVERRIDE, CHOWN, SETGID, SETUID, KILL | Root required for Postfix MTA (privileged port 25, mail delivery) |
| caddy | NET_BIND_SERVICE | Binds ports 80/443 |
| certbot | NET_BIND_SERVICE | Binds port 80 for ACME challenges |
| stalwart | NET_BIND_SERVICE | Binds ports 25, 587, 993 |
| maddy | NET_BIND_SERVICE | Binds ports 25, 587, 993 |
| postfix-dovecot | NET_BIND_SERVICE, DAC_OVERRIDE, CHOWN, SETGID, SETUID, KILL | Root required for Postfix mail delivery |
| roundcube | CHOWN, DAC_OVERRIDE, SETGID, SETUID | Startup script unpacks Roundcube and sets file owners, then Apache drops to `www-data` |
| snappymail | CHOWN, DAC_OVERRIDE, FOWNER, SETGID, SETUID | Startup script sets data file owners and modes, then PHP drops to `www-data` |
| radicale | CHOWN, DAC_OVERRIDE, SETGID, SETUID | Startup script takes ownership of `/data`, then drops to `radicale` |
| rspamd, redis, profile-server | (none) | No privileged operations needed |

### Read-Only Filesystems

All containers except the two webmail options use `read_only: true` root filesystems. Writable paths are provided as explicit tmpfs mounts:

```yaml
read_only: true
tmpfs:
  - /tmp
  - /run
```

Mail servers and Postfix have additional tmpfs mounts for spool directories.

`roundcube` and `snappymail` run on a writable root filesystem, because their upstream images rewrite their own web server and PHP settings at startup and stop working if they can't.

### Security Options

All containers include:
```yaml
security_opt:
  - no-new-privileges:true
```

This prevents privilege escalation via setuid/setgid binaries inside containers.

### Health Checks

All 5 custom Dockerfiles include container HEALTHCHECK instructions:
- **cloud-relay, postfix-dovecot, maddy:** `nc -z localhost 25` (SMTP port check)
- **stalwart:** `curl --silent --fail http://localhost:8080/` (management API check)
- **profile-server:** HTTP health endpoint check

All use consistent timing: `--interval=30s --timeout=10s --start-period=10s --retries=3`

### Verification

Run the security audit script to verify all container hardening directives:

```bash
bash scripts/verify-container-security.sh
```

This checks all compose files for `security_opt`, `cap_drop`, and `read_only` on every service, and all Dockerfiles for `HEALTHCHECK`. Returns exit code 0 only if all checks pass.

## Log Hygiene and PII Protection

DarkPipe redacts personally identifiable information (PII) from logs at default verbosity.

### What's Redacted

- **Email addresses:** Local-part is masked, domain preserved (e.g., `sender@example.com` → `s***r@example.com`). Domain is preserved because it's needed for multi-domain debugging.
- **Query string parameters:** Email and token parameters in HTTP access logs are replaced with `[REDACTED]`.
- **Tokens:** Only the first 8 characters of tokens are logged (256-bit tokens, not reconstructible).
- **Credentials:** Never logged at any verbosity level.

### Debug Mode

For troubleshooting, full PII can be restored per-binary:

| Variable | Binary | Default |
|----------|--------|---------|
| `RELAY_DEBUG=true` | Cloud relay SMTP service | `false` |
| `PROFILE_DEBUG=true` | Profile server | `false` |

**Warning:** Debug mode logs full email addresses. Use only for active troubleshooting, not in production.

### Verification

Run the static analysis script to check for unredacted PII patterns in log call sites:

```bash
bash scripts/verify-log-redaction.sh
```

## Encryption in Transit

### Internet to Cloud Relay

**Protocol:** TLS 1.2+ (STARTTLS on port 25; the relay exposes only port 25 — submission ports 465/587 live on the home device)

**Certificates:** Let's Encrypt via the certbot sidecar (separate compose file; the relay container reloads Postfix automatically when a new certificate appears)

**Configuration:**
- Opportunistic TLS by default (`smtpd_tls_security_level = may`)
- Optional strict mode (`RELAY_STRICT_MODE=true`): generates a Postfix policy map that refuses plaintext-only connections
- Modern protocol floor: SSLv3, TLS 1.0, and TLS 1.1 disabled in the relay's Postfix configuration

**Monitoring:**
- Certbot monitors certificate expiry
- Alerts sent when certificates are within 7 days of expiry
- TLS negotiation failures logged and optionally sent to webhook

### Cloud Relay to Home Device

DarkPipe supports two transport security options: WireGuard (recommended) or mTLS.

#### WireGuard Transport

**Protocol:** WireGuard (ChaCha20-Poly1305 encryption, Curve25519 key exchange, optional 256-bit `PresharedKey` for symmetric post-quantum resistance)

**Architecture:**
- Full tunnel VPN between cloud and home
- Network: 10.8.0.0/24 (cloud: 10.8.0.1, home: 10.8.0.2)
- All traffic between cloud and home flows through encrypted tunnel
- Kernel-level encryption (not userspace)

**Key Management:**
- Each endpoint has a private key and public key
- Keys generated during setup, not shared
- No PKI needed (public key-based authentication)
- **Post-quantum defense:** Supports a 256-bit `PresharedKey` or optional [Rosenpass](https://rosenpass.eu/) rotation (see [How to enable and verify post-quantum encryption](how-to/harden-post-quantum-security.md))

**Security Properties:**
- Forward secrecy (ephemeral key exchange)
- Symmetric quantum resistance against Harvest-Now, Decrypt-Later (when `PresharedKey` or Rosenpass is configured)
- Replay protection
- Identity hiding (encrypted handshake)
- NAT traversal built-in

#### mTLS Transport

**Protocol:** Strict Mutual TLS 1.3 on Go 1.27.4 with FIPS 203 `MLKEM1024` and ML-KEM hybrid key exchange (TLS 1.2 and classical-only downgrades are rejected; see [Cryptography and TLS reference](reference/cryptography.md)).

**Architecture:**
- TCP connection with certificate-based mutual authentication between cloud relay and home device
- Internal PKI via pure-Go FIPS 204 `ML-DSA-87` (`transport/pki/ca`) or `step-ca` ECDSA P-384
- PQC status reported in `transport/health`

**Certificate Management:**
- Cloud relay and home device certificates issued by the internal CA
- Automatic rotation (default: 30 days, configurable: 60/90 days) for `step-ca`

**Security Properties:**
- End-to-end NSA CNSA 2.0 alignment on the private mTLS backbone
- Post-quantum forward secrecy and mutual authentication
- No trusted third party (internal CA)

### Mail Clients to DarkPipe

Two paths, both encrypted, but reaching different machines:

**HTTPS services (webmail, dashboard, autodiscovery, profile downloads).** Clients use `mail.example.com` (and `autoconfig`/`autodiscover`), which resolve to the **cloud relay**. The relay's Caddy terminates TLS there and proxies the request into the tunnel to the home device — so the home device never needs public HTTPS of its own.

**Certificates:** Let's Encrypt via the relay's Caddy (automatic renewal)

**Mail protocols (IMAP, SMTP submission, CalDAV).** The relay does not proxy these ports into the tunnel, so clients connect **directly to the home device** at the `MAIL_HOSTNAME` address — its LAN address, or a public name with 993/587 forwarded if clients connect from outside the home network.

**Protocol:** TLS 1.2+ with TLS 1.3 + PQC hybrid key exchange (`X25519MLKEM768`) negotiated automatically for capable clients (IMAPS port 993, SMTP submission 587/STARTTLS)

**Certificates:** the home mail server's own — Stalwart, Maddy, and Postfix+Dovecot generate an **ECDSA P-384 + SHA-384** self-signed certificate with a 365-day crypto-agile lifetime by default (clients trust it once, or you mount a Let's Encrypt DNS-01 certificate for `MAIL_HOSTNAME`)

**Configuration:**
- TLS mandatory on IMAP (no plaintext IMAP on port 143)
- SMTP submission requires STARTTLS or implicit TLS
- AEAD + PFS high-strength cipher suites only (256-bit AEAD such as `TLS_AES_256_GCM_SHA384` prioritized; weak/legacy ciphers excluded)
- TLS 1.2 preserved as minimum floor for external mail client compatibility

**Autodiscovery (served over HTTPS by the relay):**
- Thunderbird autoconfig at `autoconfig.example.com`
- Outlook autodiscover at `autodiscover.example.com`
- Apple .mobileconfig profiles via the profile server (`/profile/download`)

## Encryption at Rest

### Offline Queue Encryption

When the home device is offline, the cloud relay queues mail encrypted in memory, or in S3-compatible storage if overflow is enabled. The queue is on by default and optional: set `RELAY_QUEUE_ENABLED=false` and the relay bounces mail instead of holding it. Message content is never written to the relay's disk; when the relay shuts down it writes only queue metadata (envelope sender, recipients, size) to `RELAY_QUEUE_SNAPSHOT_PATH`.

**Encryption:** `age` (`filippo.io/age v1.3.2`) with post-quantum hybrid **ML-KEM-768 + X25519** recipient key (`AGE-SECRET-KEY-PQ-1...`); legacy X25519 key files remain readable during queue drain with a rotation warning

**Process:**
1. Mail arrives at cloud relay
2. Home device is unreachable
3. Mail encrypted with `age` using the ML-KEM-768 + X25519 hybrid recipient public key
4. Encrypted message held in memory (or in S3 if overflow is enabled)
5. Original plaintext mail deleted from Postfix queue
6. When home device reconnects, encrypted message is decrypted and delivered
7. Encrypted message deleted after successful delivery

**Key Management:**
- `age` hybrid identity key generated during setup (`AGE-SECRET-KEY-PQ-1...`)
- Private key stored on cloud relay (in `/data/queue-keys/identity`, mode `0600`)
- Public key derived from identity
- Keys never transmitted (generated locally on cloud relay)

**Security Properties:**
- Encrypted messages are safe to hold in memory or S3
- Post-quantum hybrid encryption (NIST FIPS 203 ML-KEM-768 + X25519) protects queued mail against Harvest-Now, Decrypt-Later attacks
- No key escrow (only cloud relay can decrypt)

**Note:** Offline queue encryption does NOT provide end-to-end encryption. The cloud relay can decrypt messages (it must, to deliver them). For E2EE, use PGP or S/MIME at the application layer.

### Mail Storage on Home Device

Mail storage encryption depends on your mail server configuration and underlying filesystem.

**DarkPipe does NOT enforce encryption at rest for mail storage.** This is the user's responsibility.

**Recommendations:**
- Use full-disk encryption (LUKS on Linux, FileVault on macOS)
- Enable filesystem encryption (ext4 encryption, ZFS encryption, Btrfs encryption)
- Encrypt Docker volumes (via LUKS or dm-crypt)

**Mail server specifics:**
- **Stalwart:** Stores mail and settings in its data store (`/var/lib/stalwart`), supports encryption at rest (configure in the web admin)
- **Maddy:** Stores mail in maildir format, no built-in encryption (use filesystem encryption)
- **Postfix+Dovecot:** Stores mail in maildir format, no built-in encryption (use filesystem encryption)

## Post-Quantum Cryptography

DarkPipe defends against **Harvest-Now, Decrypt-Later (HNDL)** attacks by hardening confidentiality and key-exchange layers immediately (`age` `ML-KEM-768 + X25519` offline queue, strict TLS 1.3 `MLKEM1024` / `ML-DSA-87` private mTLS, 256-bit WireGuard `PresharedKey`, and 256-bit AEAD / unpinned curves on perimeter TLS) while preserving external email interoperability:

- **Why & what we are waiting on:** [About DarkPipe's post-quantum security posture](post-quantum-security.md)
- **Step-by-step operator tasks:** [How to enable and verify post-quantum encryption](how-to/harden-post-quantum-security.md)
- **Algorithms, parameters & telemetry:** [Cryptography and TLS reference](reference/cryptography.md)
- **Architectural decision record:** [ADR-0007](adr/ADR-0007-post-quantum-cryptography-posture.md)

## Email Authentication

DarkPipe implements industry-standard email authentication mechanisms to prevent spoofing and improve deliverability.

### SPF (Sender Policy Framework)

**Purpose:** Authorize which mail servers can send mail for your domain

**Record example:**
```
example.com. IN TXT "v=spf1 mx -all"
```

**Interpretation:**
- `v=spf1` - SPF version 1
- `mx` - Mail can be sent from servers listed in MX records
- `-all` - Reject mail from any other servers (hard fail)

**Generated by:** dns-setup tool

### DKIM (DomainKeys Identified Mail)

**Purpose:** Cryptographically sign outbound mail to prove authenticity

**Process:**
1. Outbound mail is signed by **Rspamd on the home device** (the DKIM private key lives on the home device — never on the cloud relay)
2. The signed message travels over the transport to the relay, which delivers it
3. Receiving servers verify the signature against the public key in DNS

**Key size:** 2048-bit RSA (industry standard)

**Keys and selector:** `dns-setup` generates the key pair and publishes the DNS record; the private key must be installed on the home device as `home-device/spam-filter/rspamd/dkim-keys/<domain>.<selector>.key`, mode 0640 and owned by the Rspamd container's user and group (`_rspamd`, uid and gid 11333; the Maddy profile signs with the same file and reads it through that group), as the [README Quick Start](../README.md#4-publish-dns-records) shows; and `DKIM_SELECTOR` in `home-device/.env` must match the published selector. Selectors are time-based (`darkpipe-<year>q<quarter>`) to support automated quarterly rotation via `dns-setup --rotate-dkim`.

**Record example:**
```
darkpipe-2026q4._domainkey.example.com. IN TXT "v=DKIM1; k=rsa; p=MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQC..."
```

### DMARC (Domain-based Message Authentication, Reporting & Conformance)

**Purpose:** Define policy for handling mail that fails SPF/DKIM checks

**Record example:**
```
_dmarc.example.com. IN TXT "v=DMARC1; p=none; sp=quarantine; rua=mailto:postmaster@example.com"
```

**Interpretation:**
- `p=none` - Monitor only (the default dns-setup publishes; subdomains still get `sp=quarantine`)
- `p=quarantine` - Quarantine mail that fails SPF/DKIM
- `rua=mailto:postmaster@example.com` - Send aggregate reports to this address (set with `--dmarc-rua`)

**Policy options:**
- `p=none` - Monitor only (no action taken)
- `p=quarantine` - Quarantine suspicious mail (recommended for new deployments)
- `p=reject` - Reject mail that fails SPF/DKIM (strict, use after IP warmup)

**Generated by:** dns-setup tool

## Spam Filtering

DarkPipe uses Rspamd for spam filtering with greylisting.

**Rspamd:**
- Modern spam filtering engine
- Bayesian classifier (learns from spam and ham samples)
- DNS blocklists (RBL checks)
- Header and body analysis
- Configurable thresholds

**Greylisting:**
- Temporary rejection of mail from unknown senders
- Legitimate mail servers retry, spammers typically don't
- Redis backend for greylist state
- Reduces spam by 70-90% without false positives

**Configuration:**
- Default thresholds: reject score 15+, greylist score 6-15, allow score < 6
- Customize via home-device/spam-filter/rspamd/local.d/
- Rspamd's scanner, milter proxy and controller refuse file-path message inputs (`allow_file_and_shm_inputs = false`), so another container on the Docker network can't make Rspamd read the DKIM private key or other files
- Web UI for statistics and management (port 11334)

## Threat Model

DarkPipe is designed to protect against specific threats. Understanding what DarkPipe does and does NOT protect against is critical for proper security evaluation.

### What DarkPipe Protects Against

**1. Cloud provider reading your mail**
- Traditional email services (Gmail, Outlook, ProtonMail) store your mail on their servers
- Providers can read your mail (for ads, analysis, legal requests, or data breaches)
- DarkPipe eliminates this: mail is stored only on your hardware

**2. Mass surveillance of stored mail**
- Intelligence agencies or attackers targeting mail storage at providers
- DarkPipe separates relay from storage - no mailbox on cloud relay
- Attackers must target individual home devices (not scalable for mass surveillance)

**3. Third-party data breaches of mail storage**
- Data breaches at email providers expose millions of mailboxes
- DarkPipe: no mailbox on cloud relay means no mailbox to breach
- Your mail is only vulnerable if your home device is compromised (under your control)

**4. Unauthorized access to historical email**
- Cloud providers retain mail indefinitely (for legal/compliance reasons)
- DarkPipe: you control retention policy on your home device
- Delete mail permanently when you want, no provider retention

### What DarkPipe Does NOT Protect Against

**1. Compromised home device**
- If your home device is compromised (malware, unauthorized physical access), your mail is accessible
- Mitigation: Use strong passwords, keep software updated, enable disk encryption, physical security

**2. Nation-state targeting of your specific VPS**
- Advanced attackers can intercept mail in transit at the cloud relay
- While DarkPipe encrypts transport, a compromised cloud relay can decrypt mail before forwarding
- Mitigation: Use end-to-end encryption (PGP, S/MIME) if you're a high-risk target

**3. Malware on your endpoints (mail clients)**
- Compromised phone, laptop, or desktop can read mail via IMAP
- DarkPipe does not protect endpoint security
- Mitigation: Keep devices updated, use antivirus, avoid untrusted software

**4. Social engineering**
- Phishing, impersonation, credential theft, or manipulation
- DarkPipe cannot prevent users from being tricked into revealing credentials or clicking malicious links
- Mitigation: User education, strong passwords, 2FA where possible

**5. Man-in-the-middle attacks on endpoints**
- If an attacker compromises your network or device to intercept TLS
- DarkPipe uses TLS, but compromised endpoints can't verify certificates
- Mitigation: Secure your network (WPA3, VPN), verify TLS certificates

**6. Traffic analysis**
- Timing, volume, and metadata analysis can reveal communication patterns
- DarkPipe does not hide metadata (sender, recipient, timestamp, size)
- Mitigation: Use Tor or VPN for relay connections (not officially supported)

### Cloud Relay Trust Assumptions

**The cloud relay is a trusted component.**

If the cloud relay VPS is compromised, an attacker could:
- Read mail in transit (before encryption or after decryption)
- Modify mail in transit
- Redirect mail to different destinations
- Decrypt offline queue (age private key is on cloud relay)

**What an attacker CANNOT do even if cloud relay is compromised:**
- Access stored mail on home device (none is stored on cloud relay)
- Decrypt home device mail storage (keys are on home device)
- Impersonate your domain for outbound mail (requires DKIM private key rotation)

**Mitigations:**
- Choose a reputable VPS provider
- Harden cloud relay OS (firewall, automatic updates, minimal attack surface)
- Monitor cloud relay logs for suspicious activity
- Rotate DKIM keys periodically
- Use end-to-end encryption (PGP/S/MIME) for sensitive mail

## Reporting Vulnerabilities

DarkPipe takes security vulnerabilities seriously.

### How to Report

**DO NOT open a public GitHub issue for security vulnerabilities.**

Instead, use one of these private reporting methods:

**Option 1: Email**
- Send to: security@darkpipe.org (monitored by maintainers)
- Include: Detailed description, reproduction steps, impact assessment, suggested fix (if any)
- PGP key: planned at https://darkpipe.org/.well-known/pgp-key.txt (not yet published)

**Option 2: GitHub Security Advisories**
- Go to: https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/security/advisories
- Click "Report a vulnerability"
- Fill out private vulnerability report form
- This is preferred for GitHub-hosted projects

### What to Include

**Good vulnerability reports contain:**
- Vulnerability type (e.g., SQL injection, XSS, privilege escalation, authentication bypass)
- Affected component (cloud relay, home device, specific service)
- Affected versions (e.g., "v1.0.0 and earlier")
- Steps to reproduce (detailed, unambiguous)
- Proof of concept (code, curl command, screenshots)
- Impact assessment (what can an attacker do?)
- Suggested fix (if you have one)

### Response Timeline

**Acknowledgment:** 48 hours for initial response

**Triage:** 7 days to confirm and assess severity

**Fix:** Timeframe depends on severity:
- Critical (remote code execution, authentication bypass): 7-14 days
- High (privilege escalation, data exposure): 14-30 days
- Medium (DoS, minor information disclosure): 30-60 days
- Low (non-exploitable issues): 60-90 days

**Disclosure:** 90 days after initial report (or when fix is released, whichever is sooner)

### Coordinated Disclosure

We follow coordinated disclosure practices:

- Vulnerabilities are fixed privately before public disclosure
- Reporter is credited (if desired) in release notes and SECURITY.md
- Public disclosure happens AFTER fix is released and users have time to update (minimum 7 days)
- If you publicly disclose before coordinated disclosure timeline, we may fast-track public disclosure

### Bounty Program

DarkPipe does not currently offer a bug bounty program. This may change in the future if the project secures funding.

Reporters will be credited in release notes and SECURITY.md.

## Security Best Practices

**For Cloud Relay:**
- Use a reputable VPS provider with good security track record
- Enable automatic security updates (unattended-upgrades on Ubuntu/Debian)
- Configure firewall to allow only necessary ports (25, 80, 443, 51820 for WireGuard)
- Disable SSH password authentication (use SSH keys only)
- Monitor logs regularly for suspicious activity (logs redact PII by default — use `RELAY_DEBUG=true` only when actively troubleshooting)
- Use strong passwords/keys for all services
- Run `bash scripts/verify-container-security.sh` periodically to audit container hardening

**For Home Device:**
- Enable full-disk encryption (LUKS, FileVault, etc.)
- Use strong passwords for admin accounts
- Keep Docker and host OS updated
- Configure firewall (allow only necessary ports from local network)
- Physical security: lock server room/closet where home device is stored
- Regular backups (offline or encrypted cloud backups)

**For Users:**
- Use strong, unique passwords for mail accounts
- Enable app-specific passwords for mail clients (not main password)
- Keep mail clients updated (Thunderbird, Outlook, phone apps)
- Be cautious of phishing emails (verify sender before clicking links)
- Use 2FA for admin interfaces where available

## Dependencies

DarkPipe uses many open source dependencies. Security of the overall system depends on security of these dependencies.

**Key dependencies and their security status:**

- **Go standard library:** Regular security updates via Go releases
- **emersion/go-smtp, go-imap, go-msgauth:** Maintained, security-conscious author
- **Postfix, Dovecot:** Decades of security hardening, active maintenance
- **Stalwart:** Current Stalwart 1.x (tracked as a validated latest container; monitored daily for security updates)
- **Maddy:** Stable, Go-based (memory-safe language)
- **Rspamd:** Active security maintenance
- **WireGuard:** Audited, secure-by-design
- **age encryption:** Audited, modern design by Filippo Valsorda
- **Caddy, Certbot:** Active security maintenance

**Dependency management:**
- All Go dependencies listed in THIRD-PARTY-LICENSES.md
- Compatible licenses only (MIT, BSD, Apache 2.0)
- Regular updates via `go get -u` and manual testing

**Known dependency risks:**

**go-imap v2 is beta (v2.0.0-beta.8)**
- Risk: Beta software may have undiscovered bugs or security issues
- Mitigation: Monitor for updates, plan to update when v2 stable is released
- Used only in migration tool (not core mail flow)

**Stalwart (1.x, validated latest)**
- Risk: Major upstream releases (such as `0.15` → `1.x`) can introduce configuration or schema changes alongside security fixes
- Mitigation: `scripts/check-upstream-containers.py` inspects upstream changelogs and surfaces breaking changes before release; daily `.github/workflows/upstream-watch.yml` scans catch new CVEs early
- Alternative: Use Postfix+Dovecot for traditional, long-lived MTA deployments

## Security Updates

Security updates are released as patch/point versions (e.g., `vX.Y.(Z+1)`), driven by our automated daily Trivy and upstream-watch pipeline. See [Release Process — CVE & Security Point-Release Playbook](release-process.md#cve--security-point-release-playbook-vxyz1) for how advisories are detected, validated, and shipped.

**Users are strongly encouraged to:**
- Watch the GitHub repository for security advisories
- Update to latest patch version within 7 days of release
- Subscribe to release notifications (GitHub "Watch" > "Releases only")

**Update process:**
1. Pull new Docker images: `docker pull ghcr.io/<owner>/darkpipe/cloud-relay:vX.Y.Z` (owner = the repository's GitHub account)
2. Update docker-compose.yml to reference new version
3. Restart services: `docker compose up -d`
4. Verify services are healthy: `docker compose ps`

---

Last Updated: 2026-12-04

License: AGPLv3 - See [LICENSE](../LICENSE)
