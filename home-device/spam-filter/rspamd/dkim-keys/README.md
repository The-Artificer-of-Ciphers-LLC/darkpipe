# DKIM Private Keys

This directory holds DKIM private keys for Rspamd outbound signing.

## Key Naming Convention

```
{domain}.{selector}.key
```

Example: `example.com.darkpipe.key`

## Key Provisioning

1. Generate a key pair:
   ```bash
   go run dns/dkim/keygen.go
   ```
   This produces `{selector}.private.pem` and `{selector}.public.pem`.

2. Install the private key in this directory, renamed and owned by the Rspamd
   container's user (`_rspamd`, uid 11333), from the repo root:
   ```bash
   docker run --rm --user 0 --entrypoint install \
     -v "$PWD/dkim:/src:ro" \
     -v "$PWD/home-device/spam-filter/rspamd/dkim-keys:/keys" \
     rspamd/rspamd:latest \
     -o _rspamd -g _rspamd -m 0600 \
     /src/darkpipe.private.pem /keys/example.com.darkpipe.key
   ```
   A plain `cp` leaves the key owned by you, and Rspamd (which runs as uid
   11333 with all capabilities dropped) logs `Permission denied` and sends
   mail unsigned.

3. Publish the public key as a DNS TXT record:
   ```
   darkpipe._domainkey.example.com. IN TXT "v=DKIM1; k=rsa; p=<base64-public-key>"
   ```

## Security

- Private keys should have restrictive permissions (0600), owned by uid 11333
  (`_rspamd`) so the Rspamd container can read them
- Do NOT commit real private keys to version control
- The directory is mounted read-only into the Rspamd container
