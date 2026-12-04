# ADR-0007: Post-Quantum Cryptography Posture and Hybrid Transition

- Status: Accepted
- Date: 2026-12-04

## Context

DarkPipe relays personal and organizational email across public networks, a cloud VPS relay, an encrypted cloud-to-home tunnel, and a home mail server. Email traffic and queued messages are high-value targets for **Harvest-Now, Decrypt-Later (HNDL)** attacks: an adversary recording ciphertext today (on disk, S3 overflow, or network links) can decrypt it once a cryptanalytically relevant quantum computer (CRQC) breaks classical X25519, ECDH, or RSA key exchange.

By contrast, authentication signatures (DKIM, X.509 certificates) are only vulnerable to active forgery once a CRQC exists, not retroactively to passive recording.

Multiple national cybersecurity agencies have converged on concrete post-quantum cryptography (PQC) standards and migration timelines:
- **NIST**: Finalized **FIPS 203** (ML-KEM), **FIPS 204** (ML-DSA), and **FIPS 205** (SLH-DSA) in August 2024, with **NIST IR 8547** outlining the transition away from quantum-vulnerable public-key algorithms (targeted deprecation after 2030, disallowance by 2035).
- **NSA CNSA 2.0**: Establishes 2025–2033 transition gates for national security systems, specifying **ML-KEM-1024**, **ML-DSA-87**, **AES-256**, and **SHA-384+** as target algorithms, with software/networking transition beginning in 2025 and exclusive CNSA 2.0 enforcement by 2030–2033.
- **CISA, BSI (Germany), and NCSC (UK)**: Recommend immediate **hybrid** key exchange (combining a classical algorithm such as X25519 or P-384 with NIST FIPS 203 ML-KEM) for confidentiality-critical traffic while signature ecosystems (ACME, X.509 PKI, DKIM) standardize and mature.

## Decision

Adopt a threat-prioritized, defense-in-depth post-quantum cryptography posture that hardens **confidentiality and key-exchange layers immediately** using standardized FIPS 203 hybrids and 256-bit symmetric keys, while **preserving external interoperability** on public email protocols:

1. **Offline Queue at Rest (`cloud-relay/relay/queue`)**:
   - Upgrade `age` (`filippo.io/age v1.3.2`) queue encryption from classical `X25519Identity` to post-quantum hybrid **ML-KEM-768 + X25519** (`age.GenerateHybridIdentity()`, `AGE-SECRET-KEY-PQ-1...`).
   - Retain backwards-compatible loading of legacy `X25519Identity` key files (`age.ParseX25519Identity`) with a startup warning (without logging paths or key material) so operators can drain existing queues before rotating keys.

2. **Private Cloud ↔ Home mTLS Transport (`transport/mtls`, `transport/health`, `transport/pki`)**:
   - Run on **Go 1.27.4**, enforcing **strict TLS 1.3** (`MinVersion: tls.VersionTLS13`) with pure FIPS 203 `tls.MLKEM1024` prioritized alongside hybrid `CurvePreferences`: `tls.MLKEM1024`, `tls.SecP384r1MLKEM1024`, `tls.X25519MLKEM768`, and `tls.SecP256r1MLKEM768`.
   - Reject TLS 1.2 and classical-only key exchange downgrades on this private link.
   - Report `tls_curve`, `post_quantum`, `server_cert_sig_alg`, and `post_quantum_auth` telemetry in `transport/health`.
   - Support pure-Go FIPS 204 `ML-DSA-87` internal PKI certificate issuance (`transport/pki/ca`: `InitMLDSACA` + `IssueMLDSACertificate`) alongside `step-ca` ECDSA P-384, achieving end-to-end **NSA CNSA 2.0** alignment (`ML-KEM-1024` + `ML-DSA-87` + `AES-256-GCM-SHA384`) on the private mTLS backbone.

3. **Cloud ↔ Home WireGuard Tunnel (`transport/wireguard`, `deploy/wireguard`)**:
   - Enable WireGuard's built-in 256-bit **`PresharedKey`** (`crypto/rand` 32-byte base64 PSK with `ValidatePreSharedKey` and conditional `[Peer]` rendering) to provide immediate symmetric quantum resistance against HNDL attacks.
   - Document and support an optional **Rosenpass** sidecar path for continuous ML-KEM-1024 / Classic McEliece PSK rotation.

4. **Perimeter & Mail Server TLS (`cloud-relay/postfix-config`, `cloud-relay/caddy`, `home-device/postfix-dovecot`, `home-device/maddy`, `home-device/stalwart`)**:
   - Enforce AEAD + PFS-only high-strength cipher suites prioritizing 256-bit AEAD (`TLS_AES_256_GCM_SHA384`, `high` cipher class) and exclude weak/legacy ciphers (`aNULL`, `eNULL`, `EXPORT`, `DES`, `RC4`, `MD5`, `PSK`, `kRSA`).
   - Leave ECDH/KEM curve lists unpinned at OpenSSL 3.5+ / Go 1.27.4+ / Caddy 2.10+ system defaults so `X25519MLKEM768` (and newer hybrid curves) negotiate automatically without stripping future curves.
   - Upgrade self-signed mail server certificates to **ECDSA P-384 + SHA-384** with a **365-day** crypto-agile lifetime (down from RSA-2048 / 3650 days).
   - Add HTTP security headers (`Strict-Transport-Security`, `X-Content-Type-Options`, `Referrer-Policy`) on Caddy webmail/dashboard endpoints.

5. **External Interoperability Boundary**:
   - Retain TLS 1.2+ fallback on public port 25 SMTP, IMAP (993), and submission (587) so external MTAs and MUAs without TLS 1.3 or ML-KEM support can still deliver and retrieve mail.
   - Retain 2048-bit RSA DKIM signing until IETF PQC DKIM standards and DNS/verifier adoption mature.

## Consequences

- **Immediate HNDL mitigation**: Offline queued mail, Cloud ↔ Home mTLS traffic, WireGuard tunnel traffic (with PSK), and PQC-capable HTTPS/SMTP/IMAP peers gain post-quantum confidentiality today.
- **Zero-downtime queue upgrades**: Legacy X25519 `age` identities continue to decrypt queued messages until operators rotate to `AGE-SECRET-KEY-PQ-1` keys.
- **Observability**: `transport/health` explicitly surfaces `tls_curve`, `post_quantum`, `server_cert_sig_alg`, and `post_quantum_auth` status for mTLS links.
- **Controlled link assumption on mTLS**: Both Cloud Relay and Home Device mTLS endpoints must run **Go 1.27.4+** (or a compatible TLS 1.3 + `MLKEM1024` / ML-KEM hybrid + `ML-DSA-87` stack), as classical-only and TLS 1.2 clients are intentionally rejected on the private mTLS link.
- **Separated external signature migration**: While internal mTLS PKI supports pure-Go `ML-DSA-87` via `transport/pki/ca`, public X.509 certificates (ACME / Let's Encrypt) and DKIM remain classical (ECDSA P-256/P-384 and RSA-2048) until external ACME providers, `step-ca`, and IETF DKIM ecosystems ship standardized ML-DSA-87 / composite support.

## Rejected alternatives

1. **Require pure (non-hybrid) ML-KEM-1024 across public/external transports**:
   - Rejected: While Go 1.27.4 enables pure `tls.MLKEM1024` on DarkPipe's controlled private mTLS backbone, requiring pure PQC key exchange without a classical hybrid component on external transports would violate CISA/BSI/NCSC hybrid transition guidance and break external interoperability.
2. **Enforce strict TLS 1.3 + ML-KEM on public port 25 SMTP and client IMAP/submission**:
   - Rejected: Would silently drop or bounce legitimate mail from external MTAs and older mail clients that only support TLS 1.2 or classical ECDHE.
3. **Migrate DKIM to experimental PQC algorithms before IETF standardization**:
   - Rejected: Receiving MTAs would fail DKIM verification, harming deliverability with no HNDL benefit (DKIM is an integrity/authentication signature, not encryption).

## Verification

- **Offline queue (`age` ML-KEM-768 + X25519)**: `go test -race -count=1 ./cloud-relay/relay/queue/...` verifies `AGE-SECRET-KEY-PQ-1` generation, encrypt/decrypt roundtrips, and legacy X25519 key compatibility.
- **mTLS strict TLS 1.3 + CNSA 2.0 (`ML-KEM-1024` + `ML-DSA-87`)**: `go test -race -count=1 ./transport/...` verifies `tls.VersionTLS13` + `tls.MLKEM1024` and ML-KEM hybrid curve negotiation, `transport/pki/ca` (`InitMLDSACA`, `IssueMLDSACertificate`) `ML-DSA-87` certificate issuance and chain verification, rejection of TLS 1.2-only and classical-only TLS 1.3 peers, and `transport/health` `tls_curve` / `post_quantum` / `server_cert_sig_alg` / `post_quantum_auth` reporting.
- **WireGuard PSK**: `go test -race -count=1 ./transport/wireguard/...` and `bash -n deploy/wireguard/cloud-setup.sh deploy/wireguard/home-setup.sh` verify 256-bit PSK generation, validation, and `[Peer]` rendering.
- **Perimeter & mail server TLS**: `bash scripts/verify-container-security.sh`, `bash -n home-device/postfix-dovecot/entrypoint.sh home-device/maddy/entrypoint-wrapper.sh`, and `openssl s_client -tls1_3 -groups X25519MLKEM768` confirm PQC hybrid negotiation on live endpoints.

## Related Documentation

- [About DarkPipe's post-quantum security posture](../post-quantum-security.md) — Explanation of HNDL vs. CRQC threat model, agency guidance, and ecosystem dependencies
- [How to enable and verify post-quantum encryption](../how-to/harden-post-quantum-security.md) — Step-by-step operator recipes
- [Cryptography and TLS reference](../reference/cryptography.md) — Exact algorithms, cipher suites, file modes, and `transport/health` telemetry keys
- [DarkPipe Security](../security.md) — Overall security model and threat model
