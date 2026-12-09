# Deployment Options and Details

The step-by-step path from zero to working email is the **[Quick Start in the README](../README.md#quick-start)**. It is the single source of truth for getting started, so follow it first. This page covers what that path leaves out: other runtimes and stacks, the mTLS transport, DNS details, the setup wizard, onboarding more devices, monitoring, and troubleshooting.

**Time required:** about an hour of active setup, plus 4–6 weeks of gradual IP warmup before your outbound volume is treated normally by receiving providers.

## Container Runtime

All examples use `docker compose`. **Podman is fully supported** via `podman-compose` with override files (`-f docker-compose.podman.yml`). See the [Podman platform guide](../deploy/platform-guides/podman.md) for details, including rootful vs rootless requirements.

Validate your environment with:

```bash
bash scripts/check-runtime.sh
```

## DNS Names

`dns-setup` publishes most of the records for you; you add the `mail` A record yourself (Quick Start step 3):

- `relay.example.com` → your VPS IP (A record)
- `mail.example.com` → **your VPS IP** (A record, same IP as the relay) — webmail, autodiscovery, the dashboard, and profile downloads are all served by the relay under this name, so it must resolve to the relay.
- Mail *clients* (IMAP, SMTP submission, CalDAV) connect to the **home device** directly, at the address you put in `MAIL_HOSTNAME`: its LAN address for home-only clients, or a public name (e.g., dynamic DNS) with 993/587 forwarded for remote access.

## Transport

WireGuard is the recommended transport and the one the Quick Start uses. The configs it writes match the templates in [`transport/wireguard/config`](../transport/wireguard/config/templates.go). If you open a router port: forward UDP 51820 to the home device. The home side initiates the connection, so no inbound rule is strictly required if the VPS is the hub.

### mTLS alternative

mTLS is a minimal-footprint alternative that needs no tunnel: the relay dials the home device over strict TLS 1.3 mutual TLS (`ML-KEM-1024` or FIPS 203 ML-KEM hybrids) using `ML-DSA-87` certificates from the internal PKI (`transport/pki/ca`) or ECDSA P-384 + SHA-384 certificates from `step-ca`. The relay side is ready (`RELAY_TRANSPORT=mtls` plus `RELAY_CA_CERT`/`RELAY_CLIENT_CERT`/`RELAY_CLIENT_KEY` — see [configuration](configuration.md#mtls-transport)), and `deploy/pki/step-ca-setup.sh` provisions the internal CA on the home device. The checked-in home device compose files assume the WireGuard tunnel, so **WireGuard is the supported path for the standard deployment**; treat mTLS as an advanced, manual integration (see [`transport/mtls`](../transport/mtls/)).

For post-quantum key rotation, Rosenpass setup, and TLS verification steps, see [How to harden post-quantum security](how-to/harden-post-quantum-security.md) (and [Post-Quantum Security](post-quantum-security.md) for background).

## Configuration

The Quick Start configures each half with its `.env` file (`cloud-relay/.env` on the VPS, `home-device/.env` on the home device). Both `.env.example` files document every variable with defaults; the full reference is [configuration.md](configuration.md).

> **Note on `MAIL_HOSTNAME`.** The onboarding profiles and the autoconfig/autodiscover payloads use this name, and mail *clients* connect to it directly — the relay never proxies mail ports (993/587/5232) into the tunnel. Set it to the address your clients actually reach: the home device's LAN name or IP for home-only clients, or a public name (e.g., a dynamic-DNS hostname) with 993/587 port-forwarded for remote clients. The relay-side webmail/dashboard/autodiscovery services are addressed separately by `WEBMAIL_DOMAINS` in `cloud-relay/.env` (default `mail.${RELAY_DOMAIN}`) — that name must resolve to the relay.

### The setup wizard (optional)

Download the `darkpipe-setup` release asset for your platform and run the `setup` subcommand:

```bash
curl -LO https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/releases/latest/download/darkpipe-setup-linux-amd64
chmod +x darkpipe-setup-linux-amd64
./darkpipe-setup-linux-amd64 setup
```

The wizard asks (with live validation where possible):

1. Setup mode — Quick (recommended defaults) or Advanced
2. Primary mail domain
3. Cloud relay hostname (tests port 25)
4. Admin email
5. Mail server — `stalwart` (default), `maddy`, or `postfix-dovecot`
6. Webmail — `snappymail` (default), `roundcube`, or none
7. Calendar/Contacts — Stalwart built-in, Radicale, or none
8. Transport — `wireguard` (default) or `mtls`

It then generates in the current directory:

- `docker-compose.yml` — a single combined compose file with your selected services
- `.darkpipe.yml` — the saved configuration
- `secrets/admin_password.txt` — a **generated** 24-character admin password (note it; the wizard does not take a password as input)
- `secrets/dkim_private_key.pem` — a placeholder to replace with the key `dns-setup` generates
- `.darkpipe-configured` — completion marker

Re-running `setup` in the same directory offers to upgrade the existing configuration.

**The wizard is not part of the recommended path.** Its `docker-compose.yml` combines relay and home services in one file, while the Quick Start runs the relay and the home device on separate machines with the repository's own compose files and `.env` files. Use the wizard to explore stack choices and generate an admin password; configure the deployment itself with the `.env` files.

## DNS Records

`dns-setup` auto-detects your DNS provider from the domain's NS records. Cloudflare needs `CLOUDFLARE_API_TOKEN`; Route53 needs standard AWS credentials. There is no `--provider` flag. For any other provider, add the records from the printed list (or `DNS-RECORDS.md`) in your DNS control panel.

The dry run changes no DNS records. It prints every record, writes a `DNS-RECORDS.md` guide for manual entry, and generates the DKIM key pair in the `--dkim-key-dir` folder (selector format: `darkpipe-<year>q<quarter>`, e.g. `darkpipe-2026q4`). The README uses `--dkim-key-dir dkim` inside the repo clone so no step needs root; the default, `/etc/darkpipe/dkim/`, does. Use the same folder on every run, or the tool makes a new key. Outbound mail is DKIM-signed by **Rspamd on the home device**, not on the relay, so the key goes there.

You can also have the tool send a DKIM-signed test message:

```bash
./dns-setup-linux-amd64 --domain example.com --relay-hostname relay.example.com --relay-ip YOUR_VPS_IP --dkim-key-dir dkim --send-test you@external-mail.com
```

## Deploying

### Let's Encrypt and port 80

Postfix on the relay gets its TLS certificate from the certbot sidecar, a separate compose file that the Quick Start runs before Caddy.

> **Port 80 note:** caddy and the certbot sidecar both want port 80 for HTTP-01 challenges. If the sidecar logs a bind failure, `docker compose stop caddy` while the initial certificate is obtained, then restart caddy. For unattended renewal alongside caddy, switch the sidecar to a DNS-01 challenge (`--dns-cloudflare` with `CLOUDFLARE_API_TOKEN`).

The relay entrypoint watches the certificate directory and reloads Postfix automatically when the certificate appears.

### Other home device stacks

The Quick Start deploys the default stack (`--profile stalwart --profile snappymail`). Other common combinations:

```bash
# Conservative stack
docker compose --profile postfix-dovecot --profile roundcube --profile radicale up -d

# Minimal stack (low RAM)
docker compose --profile maddy --profile snappymail --profile radicale up -d
```

> **Podman users:** add `-f docker-compose.podman.yml` (and `-f docker-compose.podman-selinux.yml` on SELinux systems) after the base compose file. The home device can run rootless if you set `net.ipv4.ip_unprivileged_port_start=0`. See the [Podman guide](../deploy/platform-guides/podman.md).

Host ports on the home device: 25/587/993 (mail), 8080 (webmail), 8081 (Stalwart admin UI), 8090 (profile server), 5232 (Radicale, if used), 11334 (Rspamd admin UI).

## Testing

Beyond the checks in the Quick Start, send a test to [mail-tester.com](https://www.mail-tester.com/) and aim for 9/10 or better. If authentication fails, re-run `dns-setup --validate-only` and check that `DKIM_SELECTOR` matches the published record.

## Onboarding Devices

The profile server (host port **8090**) configures mail clients. Its web UI is at:

- `http://<HOME_DEVICE_IP>:8090/devices` on the LAN, or
- `https://mail.example.com/profile/` … `https://mail.example.com/qr/` via the relay (Basic auth with your admin credentials)

1. **iOS/macOS:** use the Add Device flow, download the generated `.mobileconfig` — one tap installs IMAP (993), SMTP (587), and CalDAV/CardDAV where applicable.
2. **Android:** generate a QR code from the web UI and scan it with K-9 Mail, FairEmail, or the Gmail app.
3. **Thunderbird / Outlook:** point them at `autoconfig.example.com` / `autodiscover.example.com`; the relay's caddy proxies the generated payloads. Manual settings: incoming = the `MAIL_HOSTNAME` address, port 993 (SSL/TLS); outgoing = same address, port 587 (STARTTLS); password = a per-device app password (see item 4).
4. **App passwords:** issue per-device app passwords from the web UI (`/devices`) instead of sharing your main password.

> **Client TLS note:** the home mail server ships a self-signed ECDSA P-384 TLS certificate with a 365-day lifetime, so a client connecting to it directly will ask you to trust it once. For remote clients, you can instead mount a Let's Encrypt (DNS-01) certificate for `MAIL_HOSTNAME` in the mail server config.

## Monitor and Maintain

**Dashboard.** The monitoring dashboard is served by the profile server at:

- `http://<HOME_DEVICE_IP>:8090/status` on the LAN
- `https://mail.example.com/status` via the relay (Basic auth)

It shows queue status, service health, certificate expiry, and recent delivery results. Liveness/readiness endpoints: `/health/live`, `/health/ready`.

**Alerts** (`home-device/.env`, then `docker compose up -d`):

```bash
MONITOR_ALERT_EMAIL=you@personal-mail.com
MONITOR_WEBHOOK_URL=https://hooks.slack.com/services/...
MONITOR_HEALTHCHECK_URL=https://hc-ping.com/your-uuid
```

**Logs.** Email addresses are redacted in logs by default (`s***r@example.com`). For active troubleshooting only:

```bash
# cloud-relay/.env
RELAY_DEBUG=true
# home-device: add PROFILE_DEBUG=true to the profile-server service in docker-compose.yml
```

**Restart** the affected containers after changing debug settings, and **turn debug off again** afterwards — it logs full PII.

**IP warmup.** For the first 4–6 weeks, ramp outbound volume gradually: week 1: 10–20 mail/day; week 2: 50–100; week 3: 200–500; weeks 4–6: your normal volume. Send to engaged recipients first, and monitor spam-folder placement and [MXToolbox](https://mxtoolbox.com/blacklists.aspx) blocklist status.

## What's Next

- **Add users and domains** — Stalwart: admin UI at `http://<HOME_DEVICE_IP>:8081`, signed in with the full `ADMIN_EMAIL` address (or via `https://mail.example.com` if you add it to the relay Caddyfile), or `./stalwart/setup-users.sh user@example.com` from `home-device/`. Maddy: `docker compose exec maddy maddy creds create user@example.com`, then `docker compose exec maddy maddy imap-acct create user@example.com` (or edit and run `home-device/maddy/setup-users.sh`). Postfix+Dovecot: edit the `vmailbox`/`virtual`/`users` files and `docker compose restart postfix-dovecot`.
- **Migrate existing mail** — see the [migration guide](migration.md) (`darkpipe-setup migrate`).
- **Tune spam filtering** — Rspamd admin UI at `http://<HOME_DEVICE_IP>:11334`; train the Bayesian filter with spam/ham samples.
- **Back up** — the `mail-data` volume on the home device (`home-device_mail-data` in `docker volume ls`) is everything; the cloud relay has nothing worth backing up. Snapshot it daily.
- **Customize** — every variable is documented in [configuration.md](configuration.md); the CLI tools in [reference/cli.md](reference/cli.md).

## Troubleshooting

**Mail not being received**

1. `dns-setup ... --validate-only` — all records pass? (MX, A, PTR especially)
2. Is port 25 reachable on the VPS? `telnet relay.example.com 25` from outside.
3. Cloud relay logs: `docker compose logs relay` — look for delivery to `10.8.0.2`.
4. Is the tunnel up? `ping 10.8.0.2` from the VPS, `sudo wg show` on both sides.

**Mail not being sent**

1. Does `https://mail.example.com` load? (caddy on the relay)
2. Home device mail server logs: `docker compose logs stalwart` (or `maddy` / `postfix-dovecot`).
3. DKIM: forward a sample to `check-auth@verifier.port25.com`; check `DKIM_SELECTOR` and the key file name.
4. Blocklists: check the relay IP on [MXToolbox](https://mxtoolbox.com/blacklists.aspx).

**Webmail not loading**

1. On the **VPS**: `docker compose ps caddy` and `docker compose logs caddy` — TLS errors? ACME failures?
2. From the VPS: `wget -qO- http://10.8.0.2:8080/` — reachable through the tunnel?
3. On the home device: `docker compose ps` — is the webmail container healthy?

**Transport tunnel down**

```bash
sudo wg show                    # both sides
sudo wg-quick down wg0 && sudo wg-quick up wg0
sudo iptables -L | grep 51820   # UDP 51820 must be allowed on the VPS
```

**Services using too much memory**

`docker stats` on the home device. For 2 GB systems: switch Stalwart → Maddy and Roundcube → SnappyMail, and review the per-service limits in `home-device/docker-compose.yml`.

**Need help?** [GitHub Discussions](https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/discussions) for questions, [GitHub Issues](https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/issues) for bugs.

---

Last Updated: 2026-12-04

License: AGPLv3 — see [LICENSE](../LICENSE)
