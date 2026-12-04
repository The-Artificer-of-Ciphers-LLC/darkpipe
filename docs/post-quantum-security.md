# DarkPipe Post-Quantum Cryptography (PQC) Posture

This document details DarkPipe's post-quantum cryptographic evaluation, agency guidance mapping, cryptographic inventory, operator migration procedures, and phased 2026–2033 transition roadmap. See [ADR-0007](adr/ADR-0007-post-quantum-cryptography-posture.md) for the architectural decision record and [Security](security.md) for the overall security model.

## Threat Model: Harvest-Now, Decrypt-Later (HNDL)

Email is a long-lived communication medium. An adversary capable of passive traffic capture (on public network links, VPS storage, or S3 overflow buckets) can store encrypted payloads today and decrypt them once a cryptanalytically relevant quantum computer (CRQC) is available to break classical X25519, ECDH, or RSA key exchange.

DarkPipe prioritizes **confidentiality and key-exchange layers first** because HNDL exposure is immediate and irreversible:
- **High HNDL urgency**: Offline queue ciphertexts at rest, Cloud ↔ Home tunnel traffic (mTLS and WireGuard), and TLS connections carrying mail or credentials.
- **Lower HNDL urgency (authentication/integrity)**: DKIM signatures and X.509 certificate signatures cannot be retroactively forged against past traffic; they become vulnerable only to active impersonation once a CRQC exists.

## Agency Guidance Mapping

| Agency / Standard | Scope & Target Algorithms | Timeline / Gates | How DarkPipe Maps |
|---|---|---|---|
| **NSA CNSA 2.0** | **ML-KEM-1024** (key establishment), **ML-DSA-87** (signatures), **AES-256** (symmetric), **SHA-384 / SHA-512** (hashing) | 2025: software/networking transition begins; 2030–2033: exclusive CNSA 2.0 enforcement | Achieves end-to-end CNSA 2.0 alignment on the private mTLS backbone (`tls.MLKEM1024` + `ML-DSA-87` + `AES-256-GCM-SHA384` on Go 1.27.4); prioritizes 256-bit AEAD, `SecP384r1MLKEM1024`, 256-bit WireGuard PSK, and ECDSA P-384 + SHA-384 transitional certs elsewhere |
| **NIST FIPS 203 / 204 / 205 & IR 8547** | **FIPS 203** (ML-KEM), **FIPS 204** (ML-DSA), **FIPS 205** (SLH-DSA) | Standards finalized Aug 2024; IR 8547 targets deprecation of quantum-vulnerable algorithms after 2030 and disallowance by 2035 | Uses FIPS 203 (`tls.MLKEM1024`, `SecP384r1MLKEM1024`, `X25519MLKEM768`, `SecP256r1MLKEM768`) and FIPS 204 (`crypto/mldsa` `ML-DSA-87`) in Go 1.27.4, OpenSSL 3.5+, and `age v1.3.2` |
| **CISA** | Post-Quantum Cryptography Initiative; prioritizes confidentiality & hybrid key exchange | Immediate inventory and hybrid migration for high-value/long-lived data | Full cryptographic inventory below; immediate hybrid PQC on offline queue and Cloud ↔ Home transport |
| **BSI (Germany)** | Hybrid key exchange combining classical ECDHE/X25519 with ML-KEM | Hybrid recommended during transition to guarantee security if either primitive weakens | Hybrid ML-KEM + X25519/P-384 across `age` queue and mTLS; WireGuard 256-bit PSK + Curve25519 |
| **NCSC (UK)** | Phased PQC migration prioritizing long-lived confidentiality and crypto-agility | Discovery & hybrid key-exchange first; signature migration as PKI ecosystems mature | 365-day self-signed cert lifetime, unpinned TLS curve defaults, and deferred DKIM/ACME signature migration |

## DarkPipe Cryptographic Inventory

| Layer | Algorithm Before | Algorithm After | HNDL Exposure | Status | Interoperability Boundary |
|---|---|---|---|---|---|
| **Offline Queue (Disk & S3)** | `age` X25519 (`AGE-SECRET-KEY-1...`) | `age` **ML-KEM-768 + X25519** hybrid (`AGE-SECRET-KEY-PQ-1...`, `filippo.io/age v1.3.2`) | **High** (stored ciphertext) | **Implemented** | Internal to cloud relay; legacy X25519 keys remain readable for queue drain |
| **Cloud ↔ Home mTLS** | TLS 1.2+ with classical ECDHE | **Strict TLS 1.3** + pure FIPS 203 `tls.MLKEM1024` & hybrids (`SecP384r1MLKEM1024`, `X25519MLKEM768`, `SecP256r1MLKEM768`) | **High** (internal mail stream) | **Supported Now (Go 1.27.4)** | Private link; both endpoints must run Go 1.27.4+ (classical-only & TLS 1.2 rejected) |
| **Internal mTLS PKI (`transport/pki/ca` & `step-ca`)** | ECDSA P-256 | Pure-Go FIPS 204 **`ML-DSA-87`** (`InitMLDSACA` + `IssueMLDSACertificate`) alongside `step-ca` ECDSA P-384 + SHA-384 (CNSA 2.0 `ML-KEM-1024` + `ML-DSA-87` + `AES-256-GCM-SHA384`) | **Low** (auth only) | **Supported Now (Go 1.27.4)** | Internal PKI; public ACME / Let's Encrypt ML-DSA certs remain on external ecosystem roadmap |
| **Cloud ↔ Home WireGuard** | Curve25519 + ChaCha20-Poly1305 | Curve25519 + ChaCha20-Poly1305 + **256-bit `PresharedKey`** (optional Rosenpass sidecar) | **High** (full tunnel traffic) | **Implemented** | Private link; PSK is standard WireGuard (`wg0.conf` `[Peer]`) |
| **Cloud Relay SMTP (Port 25)** | TLS 1.2+, default Postfix ciphers | TLS 1.2+, **`high` ciphers**, weak ciphers excluded, unpinned OpenSSL 3.5+ curves (`X25519MLKEM768` auto) | **Medium** (opportunistic STARTTLS) | **Implemented** | Public internet MTAs; TLS 1.2 preserved for external deliverability |
| **Cloud Relay HTTPS (Caddy)** | TLS 1.2/1.3, Let's Encrypt | TLS 1.3 + **`X25519MLKEM768`** (Caddy 2.10+ / Go 1.27.4+ default, unpinned), HSTS & security headers | **Medium–High** (webmail, profiles) | **Implemented** | Public browsers & MUAs; TLS 1.2 fallback preserved; public ACME ML-DSA certs deferred |
| **Home Mail Server TLS (Postfix/Dovecot/Maddy/Stalwart)** | TLS 1.2+, `medium`/default ciphers | TLS 1.2+, **AEAD-256 prioritized** (`TLS_AES_256_GCM_SHA384`, `high`), unpinned OpenSSL 3.5+ curves | **Medium–High** (IMAP 993, Submission 587) | **Implemented** | External MUAs; TLS 1.2 preserved for client compatibility |
| **Home Mail Server Self-Signed Certs** | RSA-2048, 3650-day lifetime | **ECDSA P-384 + SHA-384**, **365-day** crypto-agile lifetime | **Low** (auth only) | **Implemented** | Client trust-on-first-use or mounted Let's Encrypt DNS-01 cert |
| **Outbound Email Signing (DKIM)** | RSA-2048 (`Rspamd`) | RSA-2048 (unchanged) | **None** (integrity/auth) | **Deferred** | Public DNS & receiving MTAs; awaits IETF PQC DKIM standard |
| **Home Device Mail Storage** | User-managed (LUKS/FileVault/ZFS) | User-managed (AES-256 XTS / LUKS2 recommended) | **High** (if disk stolen) | **User Responsibility** | Local host filesystem |

## Operator Migration Guide

### 1. Rotating Legacy X25519 Offline Queue Keys

New DarkPipe deployments automatically generate a post-quantum hybrid `age` identity (`AGE-SECRET-KEY-PQ-1...`) in `/data/queue-keys/identity`.

If you are upgrading an existing cloud relay that has a legacy classical X25519 key (`AGE-SECRET-KEY-1...`), DarkPipe will still start and decrypt existing queued mail, logging:

```
WARNING: Loaded legacy classical X25519 queue identity; rotate queue key file after queue drains to enable post-quantum ML-KEM-768+X25519 encryption
```

To rotate to a post-quantum hybrid key without losing queued messages:

1. **Drain the offline queue**: Ensure the home device is online and wait until the cloud relay queue directory (and S3 overflow bucket, if configured) is empty.
2. **Stop the cloud relay**:
   ```bash
   docker compose stop cloud-relay
   ```
3. **Back up and remove the legacy identity file**:
   ```bash
   mv /data/queue-keys/identity /data/queue-keys/identity.x25519.bak
   ```
4. **Start the cloud relay**: `LoadOrCreateIdentity` will generate a new `AGE-SECRET-KEY-PQ-1...` hybrid ML-KEM-768 + X25519 key with `0600` permissions.
   ```bash
   docker compose up -d cloud-relay
   ```
5. **Verify**: Confirm the warning no longer appears in `docker compose logs cloud-relay` and the new key begins with `AGE-SECRET-KEY-PQ-1`. Securely delete the `.bak` file once verified.

### 2. Configuring WireGuard `PresharedKey` and Optional Rosenpass Sidecar

WireGuard's `PresharedKey` mixes a 256-bit symmetric key into the Noise_IKpsk2 handshake, protecting tunnel traffic against HNDL attacks even if Curve25519 is broken in the future.

#### Option A: Static 256-bit `PresharedKey` (Built-In)

1. Generate a 256-bit pre-shared key on either host (or via DarkPipe's `keygen.GeneratePreSharedKey()`):
   ```bash
   wg genpsk
   ```
2. Add the **same** `PresharedKey` line under the `[Peer]` section in `/etc/wireguard/wg0.conf` on **both** the cloud relay and the home device:
   ```ini
   [Peer]
   PublicKey = <peer-public-key>
   PresharedKey = <44-char-base64-psk>
   Endpoint = <peer-ip>:51820
   AllowedIPs = 10.8.0.0/24
   ```
3. Restart WireGuard on both sides (`systemctl restart wg-quick@wg0` or re-run `deploy/wireguard/cloud-setup.sh` / `home-setup.sh`). The setup scripts automatically check for `PresharedKey` in `/etc/wireguard/wg0.conf` and warn if it is missing.

#### Option B: Continuous Post-Quantum PSK Rotation with Rosenpass

For environments requiring automated, ephemeral post-quantum key exchange (combining **ML-KEM-1024** and **Classic McEliece**) that continuously rotates WireGuard's `PresharedKey` every ~2 minutes:

1. Install [Rosenpass](https://rosenpass.eu/) on both the cloud relay and home device.
2. Generate Rosenpass keypairs on each host and exchange public keys out-of-band.
3. Configure Rosenpass to target the `wg0` interface and peer public key; Rosenpass updates the kernel WireGuard `PresharedKey` automatically via Netlink without restarting `wg0`.

### 3. Verifying PQC TLS Negotiation

#### Public HTTPS & Mail Server Endpoints (`openssl s_client`)

Use OpenSSL 3.5+ to verify that Caddy (HTTPS 443), Postfix (SMTP 25/587 STARTTLS), and Dovecot/Stalwart/Maddy (IMAPS 993) negotiate `X25519MLKEM768`:

```bash
# Caddy HTTPS (Cloud Relay)
openssl s_client -connect mail.example.com:443 -tls1_3 -groups X25519MLKEM768 </dev/null 2>&1 | grep -E "Protocol|Cipher|Server Temp Key|Negotiated TLS1.3 group"

# IMAPS (Home Device)
openssl s_client -connect mail.example.com:993 -tls1_3 -groups X25519MLKEM768 </dev/null 2>&1 | grep -E "Protocol|Cipher|Negotiated TLS1.3 group"

# SMTP STARTTLS (Cloud Relay port 25)
openssl s_client -starttls smtp -connect mail.example.com:25 -tls1_3 -groups X25519MLKEM768 </dev/null 2>&1 | grep -E "Protocol|Cipher|Negotiated TLS1.3 group"
```

Expected output includes `Protocol: TLSv1.3` and `X25519MLKEM768` as the negotiated group.

#### Private Cloud ↔ Home mTLS (`transport/health`)

When mTLS transport is enabled, `transport/health` inspects the TLS connection state and populates `Status.Details`:
- `tls_version`: `"TLS 1.3"`
- `tls_curve`: negotiated curve name (e.g., `MLKEM1024`, `SecP384r1MLKEM1024`, `X25519MLKEM768`, or `SecP256r1MLKEM768`)
- `post_quantum`: `"true"` when pure `tls.MLKEM1024` or a FIPS 203 ML-KEM hybrid curve is negotiated
- `server_cert_sig_alg`: server certificate signature algorithm (e.g., `ML-DSA-87` or `ECDSA-SHA384`)
- `post_quantum_auth`: `"true"` when the peer certificate uses a FIPS 204 ML-DSA signature (`MLDSA44`, `MLDSA65`, `MLDSA87`)

Any attempt to connect with TLS 1.2 or a classical-only TLS 1.3 curve (such as `X25519` alone) is rejected by the mTLS listener and connector.

## Phased Transition Roadmap (2026–2033)

| Phase | Target Window | Key Milestones |
|---|---|---|
| **Phase 1: Confidentiality & Private mTLS CNSA 2.0** | **Supported Now (Go 1.27.4)** | ML-KEM-768+X25519 `age` offline queue; strict TLS 1.3 with pure `tls.MLKEM1024` + ML-KEM hybrids on private mTLS; pure-Go `ML-DSA-87` internal PKI (`transport/pki/ca`: `InitMLDSACA` + `IssueMLDSACertificate`) alongside `step-ca` ECDSA P-384 for end-to-end CNSA 2.0 (`ML-KEM-1024` + `ML-DSA-87` + `AES-256-GCM-SHA384`); `transport/health` PQC telemetry (`tls_curve`, `post_quantum`, `server_cert_sig_alg`, `post_quantum_auth`); WireGuard 256-bit `PresharedKey`; AEAD-256 & unpinned PQC curves on Caddy/Postfix/Dovecot/Maddy/Stalwart |
| **Phase 2: Automated PQC Tunnel & Mail Transport Policy** | **Next Phase (2026–2027)** | Optional Rosenpass sidecar Compose automation for continuous ML-KEM-1024 WireGuard PSK rotation; `dns-setup` automation for **MTA-STS**, **TLS-RPT**, and **DANE** TLSA records to prevent STARTTLS downgrade on port 25 |
| **Phase 3: External Ecosystem PQC Signatures** | **External Ecosystem (2027–2029)** | Adopt **ML-DSA** / composite X.509 certificates for public ACME / Let's Encrypt endpoints and external `step-ca` integrations as public CAs and ACME ecosystems add support |
| **Phase 4: PQC DKIM & Full Ecosystem Compliance** | **External Ecosystem (2029–2033)** | Track and implement IETF **PQC DKIM** signing in `Rspamd` / `dns-setup` once standardized; phase out classical-only fallbacks on external interfaces aligned with NSA CNSA 2.0 (2030–2033) and NIST IR 8547 (2030/2035) gates |
