# How to enable and verify post-quantum encryption

This guide shows you how to rotate legacy keys, configure post-quantum transport protections, and verify post-quantum negotiation on a DarkPipe deployment. For background on why DarkPipe prioritizes these controls, see [About DarkPipe's post-quantum security posture](../post-quantum-security.md). For exact algorithm names, cipher suites, and telemetry fields, see the [Cryptography and TLS reference](../reference/cryptography.md).

## Rotate a legacy X25519 `age` queue key to `ML-KEM-768 + X25519`

New deployments generate an `AGE-SECRET-KEY-PQ-1...` hybrid identity automatically. If you upgraded an existing cloud relay that still logs a legacy X25519 warning, rotate the key after draining the queue so no queued mail is lost:

1. Ensure the home device is online and wait until the cloud relay queue directory (and S3 overflow bucket, if configured) is empty.
2. Stop the cloud relay:
   ```bash
   docker compose stop cloud-relay
   ```
3. Back up and move aside the legacy identity file:
   ```bash
   mv /data/queue-keys/identity /data/queue-keys/identity.x25519.bak
   ```
4. Start the cloud relay so `LoadOrCreateIdentity` generates a new `AGE-SECRET-KEY-PQ-1...` hybrid key with `0600` permissions:
   ```bash
   docker compose up -d cloud-relay
   ```
5. Check `docker compose logs cloud-relay` to confirm the legacy X25519 warning no longer appears and verify the new identity file begins with `AGE-SECRET-KEY-PQ-1`.
6. Securely delete `/data/queue-keys/identity.x25519.bak` once verified.

## Add a 256-bit `PresharedKey` to an existing WireGuard tunnel

Choose static PSK configuration for built-in HNDL protection, or add Rosenpass if you require continuous ~2-minute ephemeral PSK rotation.

### Static 256-bit `PresharedKey`

1. Generate a 256-bit pre-shared key on either host:
   ```bash
   wg genpsk
   ```
2. Add the identical `PresharedKey` under `[Peer]` in `/etc/wireguard/wg0.conf` on **both** the cloud relay and the home device:
   ```ini
   [Peer]
   PublicKey = <peer-public-key>
   PresharedKey = <44-char-base64-psk>
   Endpoint = <peer-ip>:51820
   AllowedIPs = 10.8.0.0/24
   ```
3. Restart WireGuard on both hosts (`systemctl restart wg-quick@wg0`), or re-run `deploy/wireguard/cloud-setup.sh` and `deploy/wireguard/home-setup.sh`.

### Continuous rotation with Rosenpass (optional)

If your environment requires automated ~2-minute ML-KEM-1024 / Classic McEliece PSK rotation:

1. Install [Rosenpass](https://rosenpass.eu/) on both the cloud relay and the home device.
2. Generate a Rosenpass keypair on each host and exchange public keys out-of-band.
3. Configure Rosenpass on each host to target the `wg0` interface and the peer's public key. Rosenpass updates the kernel WireGuard `PresharedKey` via Netlink without restarting `wg0`.

## Initialize an internal mTLS CA (`ML-DSA-87` or `step-ca` ECDSA P-384)

If you use mTLS instead of WireGuard for the Cloud ↔ Home link, choose either DarkPipe's native Go 1.27.4 `ML-DSA-87` PKI or `step-ca` ECDSA P-384.

### Native `ML-DSA-87` PKI (`transport/pki/ca`)

1. Initialize the internal CA using `InitMLDSACA` (creates the CA directory with `0700`, CA certificate with `0644`, and `ML-DSA-87` private key with `0600`).
2. Issue leaf certificates for both the cloud relay and the home device using `IssueMLDSACertificate`.
3. Deploy the CA certificate, leaf certificate, and leaf key to each endpoint and ensure both endpoints run Go 1.27.4+.

### `step-ca` ECDSA P-384

1. Configure `step-ca` on the home device to issue ECDSA P-384 + SHA-384 certificates.
2. Set automatic certificate rotation to 30, 60, or 90 days (30 days is the default).
3. Distribute the internal root CA certificate to both the cloud relay and the home device.

## Regenerate ECDSA P-384 (365-day) self-signed home mail server certificates

If an existing home mail server deployment (`postfix-dovecot`, `maddy`, or `stalwart`) still uses a legacy RSA-2048 / 3650-day self-signed certificate and you are not mounting a Let's Encrypt DNS-01 certificate:

1. Stop the home mail server container:
   ```bash
   docker compose stop <mail-server-service>
   ```
2. Back up and remove the existing self-signed certificate and private key from the mail server's TLS certificate directory.
3. Generate a new ECDSA P-384 + SHA-384 certificate with a 365-day lifetime (or start the container if its entrypoint auto-generates the new ECDSA P-384 certificate when missing):
   ```bash
   openssl req -x509 -nodes -days 365 \
     -newkey ec -pkeyopt ec_paramgen_curve:secp384r1 -sha384 \
     -subj "/CN=${MAIL_HOSTNAME}" \
     -keyout tls.key -out tls.crt
   ```
4. Start the mail server container (`docker compose up -d <mail-server-service>`) and re-accept the updated certificate fingerprint in your mail clients.

## Verify post-quantum negotiation

### Public HTTPS and mail server endpoints (`openssl s_client`)

Run these checks with OpenSSL 3.5+ to confirm `Protocol: TLSv1.3` and `X25519MLKEM768` as the negotiated group:

```bash
# Caddy HTTPS (Cloud Relay)
openssl s_client -connect mail.example.com:443 -tls1_3 -groups X25519MLKEM768 </dev/null 2>&1 | grep -E "Protocol|Cipher|Server Temp Key|Negotiated TLS1.3 group"

# IMAPS (Home Device)
openssl s_client -connect mail.example.com:993 -tls1_3 -groups X25519MLKEM768 </dev/null 2>&1 | grep -E "Protocol|Cipher|Negotiated TLS1.3 group"

# SMTP STARTTLS (Cloud Relay port 25)
openssl s_client -starttls smtp -connect mail.example.com:25 -tls1_3 -groups X25519MLKEM768 </dev/null 2>&1 | grep -E "Protocol|Cipher|Negotiated TLS1.3 group"
```

### Private Cloud ↔ Home mTLS (`transport/health`)

When mTLS transport is active, inspect `Status.Details` from `transport/health` to confirm:
- `tls_version` is `"TLS 1.3"`.
- `tls_curve` is `MLKEM1024`, `SecP384r1MLKEM1024`, `X25519MLKEM768`, or `SecP256r1MLKEM768`.
- `post_quantum` is `"true"`.
- `server_cert_sig_alg` reports `ML-DSA-87` (or `ECDSA-SHA384` for `step-ca`).
- `post_quantum_auth` is `"true"` when using `ML-DSA-87` certificates.
