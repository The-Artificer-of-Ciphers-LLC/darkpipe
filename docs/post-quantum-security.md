# About DarkPipe's post-quantum security posture

DarkPipe's post-quantum cryptography (PQC) strategy prioritizes **confidentiality and key-exchange layers today** while deferring public-facing signature changes until external email and certificate ecosystems standardize them. For step-by-step operator tasks, see [How to enable and verify post-quantum encryption](how-to/harden-post-quantum-security.md). For exact algorithms, cipher suites, and telemetry keys, see the [Cryptography and TLS reference](reference/cryptography.md). For the underlying architectural decision record, see [ADR-0007](adr/ADR-0007-post-quantum-cryptography-posture.md).

## Threat model: Harvest-Now, Decrypt-Later vs. active forgery

Email is a long-lived communication medium. An adversary capable of passive traffic capture—on public network links, VPS storage, or S3 overflow buckets—can record encrypted payloads today and decrypt them once a cryptanalytically relevant quantum computer (CRQC) can break classical X25519, ECDH, or RSA key exchange. This **Harvest-Now, Decrypt-Later (HNDL)** threat is immediate and irreversible: any ciphertext captured before a system upgrades remains exposed once a CRQC arrives.

Authentication and integrity signatures behave differently:
- **Confidentiality and key exchange (high HNDL urgency):** Offline `age` queue ciphertexts at rest, Cloud ↔ Home tunnel traffic (mTLS and WireGuard), and TLS connections carrying mail or credentials must be protected against passive recording now.
- **Signatures and authentication (CRQC active forgery only):** DKIM signatures and X.509 certificate signatures cannot be retroactively forged against past traffic. They become vulnerable only to active impersonation once a CRQC exists.

## Why DarkPipe splits private and public boundaries

DarkPipe controls both ends of its internal links and its own at-rest storage, but it does not control the rest of the internet's mail servers, mail clients, or public certificate authorities. That boundary dictates where DarkPipe can enforce strict post-quantum cryptography immediately and where it must preserve classical fallback:

- **Private and at-rest layers (hardened immediately):**
  - The cloud relay's offline queue encrypts mail at rest with `age` hybrid **ML-KEM-768 + X25519** (`AGE-SECRET-KEY-PQ-1...`), while still reading legacy X25519 keys during queue drain so upgrades do not drop queued mail.
  - The private Cloud ↔ Home mTLS link runs on Go 1.27.4 and enforces strict TLS 1.3 with pure **NIST FIPS 203 `ML-KEM-1024`** and ML-KEM hybrids (`SecP384r1MLKEM1024`, `X25519MLKEM768`, `SecP256r1MLKEM768`), rejecting TLS 1.2 and classical-only curves. Its internal PKI (`transport/pki/ca`) supports pure-Go **FIPS 204 `ML-DSA-87`** certificates alongside `step-ca` ECDSA P-384, achieving end-to-end **NSA CNSA 2.0** alignment on the private backbone.
  - The Cloud ↔ Home WireGuard tunnel supports a 256-bit `PresharedKey` mixed into the Noise_IKpsk2 handshake, providing symmetric quantum resistance against HNDL attacks even if Curve25519 is broken in the future.
- **Public perimeter and mail server layers (hybrid + interoperable):**
  - Public HTTPS (Caddy), port 25 SMTP (Postfix), IMAPS (993), and Submission (587) prioritize 256-bit AEAD ciphers and leave ECDH/KEM curve lists unpinned at OpenSSL 3.5+ / Go 1.27.4+ defaults so `X25519MLKEM768` negotiates automatically with capable peers.
  - TLS 1.2 fallback remains enabled on public mail ports so external MTAs and older mail clients can still deliver and retrieve mail.
  - Self-signed home mail server certificates use ECDSA P-384 + SHA-384 with a 365-day crypto-agile lifetime rather than multi-decade RSA-2048 keys.

## How agency guidance shaped DarkPipe's posture

National cybersecurity agencies have converged on a phased transition that matches DarkPipe's split between confidentiality-first hardening and ecosystem-paced signature migration:

- **NSA CNSA 2.0 (2025–2033 gates):** Specifies ML-KEM-1024, ML-DSA-87, AES-256, and SHA-384/SHA-512, with software and networking transitions starting in 2025 and exclusive enforcement targeted for 2030–2033. DarkPipe meets full CNSA 2.0 alignment on its private mTLS backbone today (`ML-KEM-1024` + `ML-DSA-87` + `AES-256-GCM-SHA384`) and uses 256-bit AEAD, 256-bit WireGuard PSKs, and ECDSA P-384 + SHA-384 transitional certificates elsewhere.
- **NIST (FIPS 203 / 204 / 205 & IR 8547):** Finalized ML-KEM (FIPS 203), ML-DSA (FIPS 204), and SLH-DSA (FIPS 205) in August 2024, with NIST IR 8547 targeting deprecation of quantum-vulnerable public-key algorithms after 2030 and disallowance by 2035. DarkPipe adopts FIPS 203 and FIPS 204 directly via Go 1.27.4, OpenSSL 3.5+, and `age v1.3.2`.
- **CISA, BSI (Germany), and NCSC (UK):** Recommend immediate cryptographic inventory, hybrid key exchange (combining classical X25519 or P-384 with ML-KEM so security holds if either primitive weakens), and crypto-agility (shorter certificate lifetimes and unpinned defaults) while public signature ecosystems mature. DarkPipe's hybrid `age` queue, hybrid mTLS curve preferences, unpinned perimeter curves, and 365-day self-signed certificates follow this guidance directly.

## What we are waiting on

DarkPipe cannot unilaterally force post-quantum cryptography across the public email ecosystem without breaking mail delivery or client trust. Four specific dependencies remain outside DarkPipe's immediate control or await next-phase automation:

1. **Public ACME / Let's Encrypt `ML-DSA-87` certificates and client trust stores:**
   DarkPipe's private mTLS backbone already supports native Go 1.27.4 `ML-DSA-87` certificates, because DarkPipe controls both the internal CA and both tunnel endpoints. Public HTTPS, SMTP, and IMAP certificates cannot switch to `ML-DSA-87` yet because Let's Encrypt, ACME tooling, operating system trust stores, and third-party mail clients do not yet issue or trust public `ML-DSA` X.509 chains.
2. **IETF PQC DKIM standard and major receiver support:**
   Outbound DKIM signatures remain RSA-2048 because major email receivers (Gmail, Microsoft, Yahoo) reject non-standard DKIM key algorithms in DNS. Switching unilaterally to experimental PQC DKIM keys would break deliverability while offering no HNDL benefit. DarkPipe mitigates classical key exposure today via 90-day RSA-2048 key rotation (`dns-setup --rotate-dkim`).
3. **Remote internet MTA adoption of TLS 1.3 + ML-KEM (OpenSSL 3.5+):**
   DarkPipe's public endpoints negotiate `X25519MLKEM768` automatically whenever a connecting peer supports it. However, port 25 SMTP, port 587 Submission, and port 993 IMAPS retain TLS 1.2 fallback because many remote internet MTAs and mail user agents have not yet upgraded to OpenSSL 3.5+ or TLS 1.3 + ML-KEM. Dropping TLS 1.2 prematurely would silently bounce or block legitimate mail.
4. **Next-phase DarkPipe automation (Rosenpass Compose & `dns-setup` transport policy):**
   Two planned DarkPipe automation features are not yet wired into the default Compose and CLI workflows:
   - Optional **Rosenpass** sidecar Compose integration for continuous ~2-minute ML-KEM-1024 / Classic McEliece WireGuard `PresharedKey` rotation (a static 256-bit `PresharedKey` already protects the tunnel against HNDL today).
   - `dns-setup` automation for **MTA-STS**, **TLS-RPT**, and **DANE** TLSA records to harden public port 25 STARTTLS against active downgrade attacks.

## Related documentation

- [How to enable and verify post-quantum encryption](how-to/harden-post-quantum-security.md) — Step-by-step operator recipes
- [Cryptography and TLS reference](reference/cryptography.md) — Exact algorithms, cipher suites, file permissions, and health telemetry keys
- [ADR-0007: Post-Quantum Cryptography Posture](adr/ADR-0007-post-quantum-cryptography-posture.md) — Architectural decision record and rejected alternatives
- [DarkPipe Security](security.md) — Overall security model and threat model
