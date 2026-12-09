# DarkPipe

**Your email. Your hardware. Your rules.**

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL%203.0-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go)](go.mod)
[![GitHub Release](https://img.shields.io/github/v/release/The-Artificer-of-Ciphers-LLC/darkpipe)](https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/releases)
[![Build Status](https://img.shields.io/github/actions/workflow/status/The-Artificer-of-Ciphers-LLC/darkpipe/release.yml)](https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/actions)
[![Platform Support](https://img.shields.io/badge/platform-linux%2Famd64%20%7C%20linux%2Farm64-lightgrey)](deploy/platform-guides/)

DarkPipe is a complete self-hosted email sovereignty stack. A minimal cloud relay handles internet-facing SMTP (receiving and sending), then passes messages over an encrypted tunnel to a mail server running on hardware you control at home. The relay keeps no mailbox of its own. You choose your mail server, webmail client, and groupware components through a modular build system. The system includes automated DNS authentication, encrypted offline queuing, device onboarding via QR codes and profiles, monitoring with a web dashboard, and migration tools for 7 popular providers.

Your mailbox lives on your hardware, and mail is encrypted on its way between the relay and your home. The cloud relay keeps no mailbox. By default it holds mail in an encrypted in-memory queue while your home device is offline, and you can turn that queue off. From the outside, it still works like normal email.

## Architecture

```
Internet ──> Cloud Relay (VPS) ──[WireGuard/mTLS]──> Home Device (your hardware)
                  │                                           │
             Postfix MTA + relay daemon             Mail Server
             (no mailbox; encrypted queue,          (Stalwart/Maddy/Postfix+Dovecot)
              optional, only while home offline)    Webmail (SnappyMail/Roundcube)
             Caddy (webmail, autodiscovery,         Calendar/Contacts (Radicale/Stalwart)
              dashboard — proxied into tunnel)      Rspamd (spam filter, DKIM signing)
             Certbot (Let's Encrypt)                Profile server (onboarding, dashboard)
```

**Data flow:**

- **Inbound**: Internet → Cloud Relay → Encrypted Transport → Home Device → Mailbox
- **Outbound**: Mail Client → Home Device → Encrypted Transport → Cloud Relay → Internet
- **Offline**: Cloud Relay queues mail encrypted in memory and drains it when Home Device reconnects (on by default; set `RELAY_QUEUE_ENABLED=false` to bounce instead)

**Key principle:** The cloud relay keeps no mailbox. It's a pass-through gateway that ensures deliverability while your storage remains on hardware you physically control. The only mail it holds is the optional encrypted offline queue, kept in memory and only while your home device is unreachable. The queue is on by default; set `RELAY_QUEUE_ENABLED=false` and the relay holds no mail at all, bouncing it while your home device is offline. The relay does handle mail as it passes through, so a compromised VPS could read mail in transit and decrypt the queue, but not the mail stored at home. See [What happens if my VPS is compromised?](docs/faq.md#what-happens-if-my-vps-is-compromised)

## Features

**Mail Server Options**
- Stalwart (modern all-in-one with IMAP4rev2, JMAP, built-in CalDAV/CardDAV)
- Maddy (minimal Go-based single binary)
- Postfix + Dovecot (traditional battle-tested MTA + IMAP)

**Webmail Options**
- Roundcube (traditional, feature-rich, PHP-based)
- SnappyMail (modern, fast, lightweight)

**Calendar and Contacts**
- Radicale CalDAV/CardDAV server (for Maddy and Postfix+Dovecot)
- Stalwart built-in CalDAV/CardDAV (when using Stalwart mail server)
- Shared family calendars and contacts

**Transport Security**
- WireGuard full tunnel (kernel-level encryption with 256-bit `PresharedKey`)
- Strict TLS 1.3 mTLS with `ML-KEM-1024`/hybrids and `ML-DSA-87`/ECDSA P-384 internal PKI
- Automatic certificate rotation (configurable: 30/60/90 days)
- TLS 1.2+ enforced on all IMAP provider connections

**Container Security**
- All containers run with `no-new-privileges` and `cap_drop: ALL`
- Read-only root filesystems with explicit tmpfs mounts
- Docker HEALTHCHECK on all custom images
- PII-redacted logging by default (email addresses masked in logs)

**DNS Automation**
- SPF, DKIM, DMARC record generation and validation
- DNS API integration (Cloudflare, Route53)
- Manual DNS guide fallback for any provider
- Automated DKIM key rotation

**Offline Queue**
- Optional encrypted in-memory queue with `age` ML-KEM-768+X25519 hybrid encryption (`filippo.io/age`), on by default (`RELAY_QUEUE_ENABLED`)
- S3-compatible overflow storage (Storj, AWS S3, MinIO)
- Configurable queue-or-bounce behavior
- Automatic drain when home device reconnects

**Device Onboarding**
- Apple .mobileconfig profiles (iOS/macOS one-tap setup)
- QR codes for mobile configuration
- Thunderbird/Outlook autodiscovery
- App-generated passwords for mail clients

**Mail Migration**
- Migrate from 7 providers: Gmail, Outlook/Microsoft 365, iCloud, MailCow, Mailu, docker-mailserver, generic IMAP
- OAuth2 device flow for Gmail and Outlook (no browser redirect needed)
- Dry-run mode (safe migration testing before applying)
- Progress tracking and folder mapping

**Multi-Architecture**
- Pre-built Docker images for amd64 and arm64
- GitHub Actions custom build pipeline for component selection
- Runs on Raspberry Pi 4+, x64/arm64 Docker hosts, NAS platforms

**Monitoring**
- Web-based monitoring dashboard
- Mail queue health and delivery status tracking
- Certificate expiry alerts and automatic renewal
- Alert notifications via webhook or email

**Spam Filtering**
- Rspamd spam filter with greylisting
- Redis backend for statistics and temporary storage
- Configurable thresholds and custom rules

**Multi-User, Multi-Domain**
- Support for multiple users and domains
- Email aliases and catch-all addresses
- User management via mail server admin interfaces

## Status

DarkPipe is young: development started in February 2026 and one maintainer builds it. This section says what the repository's automated checks cover and what they don't, so you know what you're trusting with your email.

**Checked on every pull request (CI):**

- `go vet` and the unit tests for all three Go modules (87 test files across 53 packages).
- Every container image (cloud relay, Stalwart, Maddy, Postfix + Dovecot, profile server) builds with Podman, and the Docker Compose files and Podman and SELinux overlays validate.
- Container security, log redaction, runtime compatibility and upstream image checks.
- Dry runs of the infrastructure and device connectivity validators. These test the validation tooling, not a live deployment.
- The website builds.

**Checked on every release:** `darkpipe-setup`, `dns-setup` and `profile-server` build for Linux and macOS on amd64 and arm64, with SHA256 checksums, and the container images are published to GHCR for linux/amd64 and linux/arm64.

**Not covered by automated tests yet:**

- A full mail round trip between a real VPS, a home device and outside mail providers. The procedure is in [Mail round-trip testing](docs/validation/mail-roundtrip.md); no recorded run is published in the repository yet.
- The integration suites in [`tests/`](tests/) (device profiles, monitoring, migration). They need running services and aren't part of CI.
- Mail clients and device onboarding. The last [device connectivity report](docs/validation/device-connectivity-report.md) (March 2026) couldn't run because its test domain had no DNS records.
- Specific VPS providers. None in the [VPS providers guide](docs/vps-providers.md) is marked as tested.
- The platform guides below, and arm64 in general: CI runs on x86-64 Linux only, so arm64 images are built but not exercised.

If you run DarkPipe on a setup that isn't listed here, please say what worked and what didn't in [GitHub Discussions](https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/discussions).

## Quick Start

This is the one recommended path from nothing to sending and receiving real email: a cloud relay on a VPS, an encrypted WireGuard tunnel, and the default stack (Stalwart + SnappyMail) on a home device. Every choice below is a default. [Deployment options and details](docs/quickstart.md) covers everything this path leaves out (other mail servers, mTLS, Podman, manual DNS, monitoring) and has the [troubleshooting](docs/quickstart.md#troubleshooting) steps.

Replace `example.com` with your domain throughout.

### What you need

- **A domain name** you control, with the ability to add DNS records. A Cloudflare or Route53 account lets the DNS tool publish records for you; any other provider works with manual entry.
- **A VPS that can use port 25.** 1 vCPU, 1 GB RAM and 20 GB SSD is enough. Many providers block port 25 on new accounts until you ask, so check yours and request it before you start. See [VPS providers](docs/vps-providers.md).
- **A home device** that runs containers: a Raspberry Pi 4 (4 GB) or any x64/arm64 Linux host with Docker 24+. [Platform guides](deploy/platform-guides/) cover NAS, Proxmox and macOS.
- **About an hour** of setup, then 4–6 weeks of gradual IP warmup before receiving providers fully trust your outbound mail.

### 1. Prepare the VPS

On the VPS, set the hostname, install Docker, and check that port 25 is open:

```bash
hostnamectl set-hostname relay.example.com
apt update && apt upgrade -y
curl -fsSL https://get.docker.com | sh
apt install -y telnet
telnet gmail-smtp-in.l.google.com 25
```

You should see a `220 ... ESMTP` greeting (type `QUIT` to exit). A timeout means port 25 is blocked; ask your provider to open it.

In your provider's control panel, set the **reverse DNS (PTR)** for the VPS IP to `relay.example.com`. Receiving servers check it.

Then clone the repository on **both** the VPS and the home device:

```bash
git clone https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe.git
cd darkpipe
```

### 2. Build the encrypted tunnel

WireGuard connects the two machines over `10.8.0.0/24` (VPS `10.8.0.1`, home `10.8.0.2`). On **both** machines, generate a key pair:

```bash
sudo apt install -y wireguard-tools
PRIVATE_KEY=$(wg genkey)
echo "Private key: $PRIVATE_KEY"
echo "Public key:  $(echo "$PRIVATE_KEY" | wg pubkey)"
```

On the **VPS only**, generate a pre-shared key, which both machines use. It protects tunnel traffic against future quantum decryption ([post-quantum security](docs/post-quantum-security.md)):

```bash
PSK=$(wg genpsk)
echo "PresharedKey: $PSK"
```

On the **VPS**, create `/etc/wireguard/wg0.conf`:

```ini
[Interface]
Address = 10.8.0.1/24
PrivateKey = <cloud-private-key>
ListenPort = 51820

[Peer]
PublicKey = <home-public-key>
PresharedKey = <preshared-key>
AllowedIPs = 10.8.0.2/32
```

On the **home device**, create `/etc/wireguard/wg0.conf`:

```ini
[Interface]
Address = 10.8.0.2/24
PrivateKey = <home-private-key>

[Peer]
PublicKey = <cloud-public-key>
PresharedKey = <preshared-key>
Endpoint = <VPS-public-IP>:51820
AllowedIPs = 10.8.0.1/32
PersistentKeepalive = 25
```

Install and start the tunnel with the repo's helper scripts, from the repo clone on each machine:

```bash
# On the VPS
sudo ./deploy/wireguard/cloud-setup.sh /etc/wireguard/wg0.conf

# On the home device
sudo ./deploy/wireguard/home-setup.sh /etc/wireguard/wg0.conf
```

Check the tunnel in both directions before going on: `ping -c 3 10.8.0.2` from the VPS and `ping -c 3 10.8.0.1` from the home device.

### 3. Configure both halves

Each half ships a documented `.env.example`. Copy it on each machine:

```bash
# On the VPS
cd darkpipe/cloud-relay && cp .env.example .env

# On the home device
cd darkpipe/home-device && cp .env.example .env
```

In **`cloud-relay/.env`**, set:

```bash
RELAY_HOSTNAME=relay.example.com     # must match your PTR record
RELAY_DOMAIN=example.com
RELAY_HOME_ADDR=10.8.0.2:25          # home device on the tunnel
HOME_DEVICE_IP=10.8.0.2
ADMIN_USER=admin                     # Basic Auth user for the dashboard
ADMIN_PASSWORD_HASH='<bcrypt-hash>'  # generate with: docker run --rm -it caddy:2-alpine caddy hash-password
CERTBOT_EMAIL=admin@example.com      # for Let's Encrypt
```

The `-it` lets Caddy prompt you for the password. Keep the hash in single quotes: it contains `$` signs, which Docker Compose would otherwise try to expand as variables.

In **`home-device/.env`**, set:

```bash
MAIL_DOMAIN=example.com
MAIL_HOSTNAME=<home device LAN address>   # what your mail clients connect to (see below)
ADMIN_EMAIL=admin@example.com
ADMIN_PASSWORD=<a-strong-password>        # you'll use this for webmail
DKIM_SELECTOR=darkpipe-2026q4             # confirm in step 4
```

Mail clients connect to `MAIL_HOSTNAME` directly; the relay never proxies mail ports. For clients on your home network, use the home device's LAN address (for example `192.168.1.50`). For access from outside, use a public name for the home device with ports 993 and 587 forwarded. Webmail, the dashboard and device onboarding use `mail.example.com`, which points at the relay.

Add this A record to your DNS now:

- `mail.example.com` → **your VPS IP** (the same IP as `relay.example.com`)

### 4. Publish DNS records

On the home device (where the DKIM key will live), go to the repo clone and download the DNS tool for your platform (`linux-amd64` or `linux-arm64`). Every step here runs as your normal user, without `sudo`:

```bash
cd ~/darkpipe   # the repo clone on the home device
curl -LO https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/releases/latest/download/dns-setup-linux-arm64
chmod +x dns-setup-linux-arm64
```

Preview the records. This changes nothing in your DNS, but it does write two things in the clone: the DKIM key pair in `dkim/` and a `DNS-RECORDS.md` guide. Both are ignored by git, so the private key can't be committed by accident.

```bash
./dns-setup-linux-arm64 \
  --domain example.com \
  --relay-hostname relay.example.com \
  --relay-ip <VPS-public-IP> \
  --dkim-key-dir dkim
```

It lists MX, A, SPF, DKIM, DMARC and autoconfig/autodiscover records. If your mail apps will reach the home device by a name outside your home network, add `--mail-hostname` with that name to get mail SRV records too. Pass the same `--dkim-key-dir dkim` on every run, so `--apply` publishes the key you just made instead of creating a new one (the default, `/etc/darkpipe/dkim`, needs root). Note the DKIM selector it prints (for example `darkpipe-2026q4`) and put it in `home-device/.env` as `DKIM_SELECTOR`.

Apply the records. The tool detects your DNS provider from the domain's NS records: Cloudflare needs a token, Route53 needs standard AWS credentials, and any other provider means adding the printed records by hand.

```bash
export CLOUDFLARE_API_TOKEN=<your-token>     # Cloudflare only
# or: export AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=...   # Route53 only
./dns-setup-linux-arm64 \
  --domain example.com \
  --relay-hostname relay.example.com \
  --relay-ip <VPS-public-IP> \
  --dkim-key-dir dkim \
  --apply
```

Install the DKIM key where Rspamd signs your outgoing mail. The file must be named `<domain>.<selector>.key`, and it must belong to the Rspamd container's own user and group (`_rspamd`, uid and gid 11333), because only that user and group can read it (the Maddy profile reads the same key through the group). This command copies the key and hands it to that user in one step, using the Rspamd image itself, so it still needs no `sudo`:

```bash
mkdir -p home-device/spam-filter/rspamd/dkim-keys
docker run --rm --user 0 --entrypoint install \
  -v "$PWD/dkim:/src:ro" \
  -v "$PWD/home-device/spam-filter/rspamd/dkim-keys:/keys" \
  rspamd/rspamd:latest \
  -o _rspamd -g _rspamd -m 0640 \
  /src/darkpipe-2026q4.private.pem /keys/example.com.darkpipe-2026q4.key
```

Don't use a plain `cp` here: the copy stays owned by you, Rspamd can't read it, and your mail goes out unsigned, so the DKIM check in step 6 fails.

DNS takes 5–60 minutes to propagate. Then validate, and only go on once every check passes:

```bash
./dns-setup-linux-arm64 \
  --domain example.com \
  --relay-hostname relay.example.com \
  --relay-ip <VPS-public-IP> \
  --validate-only
```

### 5. Deploy the services

**On the VPS**, start the relay first (it runs without TLS until a certificate appears), get the Let's Encrypt certificate with the certbot sidecar, then start Caddy:

```bash
cd darkpipe/cloud-relay
docker compose up -d relay
docker compose -f docker-compose.yml -f certbot/docker-compose.certbot.yml up -d certbot
docker compose -f docker-compose.yml -f certbot/docker-compose.certbot.yml logs certbot | tail   # expect "Certificate obtained successfully"
docker compose up -d caddy
docker compose ps
```

You should see `darkpipe-relay` and `caddy` up and healthy. If certbot can't bind port 80, see the [port 80 note](docs/quickstart.md#lets-encrypt-and-port-80).

**On the home device:**

```bash
cd darkpipe/home-device
docker compose --profile stalwart --profile snappymail up -d
docker compose ps
```

You should see five healthy containers: `stalwart`, `snappymail`, `rspamd`, `redis` and `profile-server`. There's no Caddy on the home device; the relay's Caddy is the front door.

### 6. Send and receive your first email

1. From an outside account, send a message to `admin@example.com`.
2. Open webmail at `https://mail.example.com` and log in with `admin@example.com` and the `ADMIN_PASSWORD` from step 3. The message should be there.
3. Reply from webmail and check that it arrives (look in spam first; a new IP has no reputation yet).
4. Send a message to `check-auth@verifier.port25.com`. The reply should show SPF, DKIM and DMARC all passing.

For the first 4–6 weeks, keep outbound volume low and send to people who reply; see [IP warmup](docs/quickstart.md#monitor-and-maintain).

### 7. Put mail on your phone

From a device on your home network, open the profile server at `http://<home-device-LAN-address>:8090/devices`:

- **iPhone/Mac:** use *Add Device* and download the generated profile; one tap sets up IMAP, SMTP and calendar/contacts.
- **Android:** generate a QR code and scan it with your mail app.

The home mail server uses a self-signed certificate, so your device asks you to trust it once.

**Next:** [Migrate existing mail](docs/migration.md) · [Deployment options and details](docs/quickstart.md) · [Configuration reference](docs/configuration.md)

## Stack Configurations

DarkPipe provides two pre-built stack configurations:

| Stack         | Mail Server       | Webmail      | Calendar/Contacts        | Use Case                      |
|---------------|-------------------|--------------|--------------------------|-------------------------------|
| **Default**   | Stalwart 1.2      | SnappyMail   | Stalwart built-in        | Most users, modern features   |
| **Conservative** | Postfix + Dovecot | Roundcube    | Radicale                 | Traditional, battle-tested    |

**Custom builds:** Fork the repository and trigger the "Build Custom Stack" GitHub Actions workflow to select your own component combination.

## Supported Platforms

DarkPipe runs on any Docker-capable system. Platform-specific guides available:

- [Raspberry Pi 4+](deploy/platform-guides/raspberry-pi.md) (arm64, 4GB+ RAM recommended)
- [TrueNAS Scale 24.10+](deploy/platform-guides/truenas-scale.md)
- [Unraid](deploy/platform-guides/unraid.md)
- [Proxmox LXC](deploy/platform-guides/proxmox-lxc.md)
- [Synology NAS](deploy/platform-guides/synology-nas.md) (Container Manager)
- [Mac Silicon](deploy/platform-guides/mac-silicon.md) (Apple M-series)
- Any Docker-capable x64 or arm64 Linux host

**Minimum home device requirements:** 2GB RAM (4GB recommended), 20GB storage, Docker 24+ (or Podman 5.3+)

## Documentation

- **Learn** — [Quick Start](#quick-start): the one recommended path from zero to your first email, step by step
- **How to** — [Deployment options and details](docs/quickstart.md): other stacks, mTLS, Podman, DNS, monitoring and troubleshooting · [Harden post-quantum security](docs/how-to/harden-post-quantum-security.md): rotate queue keys, add WireGuard PSKs, and verify PQC TLS · [Migration guide](docs/migration.md): import mail from 7 providers · [Moving an existing Stalwart install](docs/stalwart-1x-migration.md): for `stalwart` profile users on v1.1.3 to v1.2.1 · [Platform guides](deploy/platform-guides/): Raspberry Pi, NAS, Proxmox, macOS
- **Reference** — [Configuration](docs/configuration.md): every variable and profile · [Cryptography](docs/reference/cryptography.md): algorithms, key formats, and TLS/PKI specs · [CLI reference](docs/reference/cli.md): `dns-setup` and `darkpipe-setup` · [VPS providers](docs/vps-providers.md): port 25 compatibility
- **Understand** — [Architecture](docs/architecture.md): the split design and why · [Security model](docs/security.md): threat model and encryption · [Post-quantum security](docs/post-quantum-security.md): PQC posture, HNDL threat model, and roadmap
- [FAQ](docs/faq.md): common questions and troubleshooting · [Contributing](docs/contributing.md): development setup and conventions

## Community and Support

**Questions and discussions:** [GitHub Discussions](https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/discussions)

**Bug reports:** [GitHub Issues](https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/issues)

**Contributing:** See [docs/contributing.md](docs/contributing.md)

We welcome contributions of all kinds: bug reports, feature suggestions, documentation improvements, code contributions, platform testing, and helping other users in discussions.

## Sustainability

DarkPipe is AGPLv3 licensed and community-driven. Development is funded by donations:

- [GitHub Sponsors](https://github.com/sponsors/trek-e)
- [Open Collective](https://opencollective.com/darkpipe)
- [Liberapay](https://liberapay.com/darkpipe)
- [Ko-fi](https://ko-fi.com/darkpipe)

Your support helps keep this project independent and focused on user sovereignty.

## License

Copyright (C) 2026 The Artificer of Ciphers, LLC

This program is free software: you can redistribute it and/or modify it under the terms of the GNU Affero General Public License as published by the Free Software Foundation, either version 3 of the License, or (at your option) any later version.

See [LICENSE](LICENSE) for full license text.

Third-party dependencies: [THIRD-PARTY-LICENSES.md](THIRD-PARTY-LICENSES.md)

---

**Built because your inbox shouldn't live on someone else's computer.**
