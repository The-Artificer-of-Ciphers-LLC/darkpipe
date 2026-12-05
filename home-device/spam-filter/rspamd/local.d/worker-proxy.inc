# Rspamd milter proxy worker settings, merged into the image's defaults.
#
# The proxy listens on *:11332 inside the container and is the milter that the
# mail servers connect to over the darkpipe Docker network. Refuse client-named
# message sources (the File, Path and Shm request headers) so a neighbouring
# container cannot make Rspamd read files that the _rspamd user can read, such
# as the DKIM private keys in /var/lib/rspamd/dkim. Milter traffic is not affected.
# Available since Rspamd 4.1.5; the default becomes false in the next major release.
allow_file_and_shm_inputs = false;

# Rspamd reads only local.d/worker-proxy.inc for this worker, so these settings
# live here (they used to sit in an ignored worker-proxy.conf). The listen
# address (*:11332) comes from the image's RSPAMD_LOCAL_ADDR, and milter mode is
# already on in the defaults.

# Scan in the proxy itself instead of forwarding each message to the normal worker
upstream "local" {
    default = yes;
    self_scan = yes;
}

# Generous timeout for large messages (the default is 60 seconds)
timeout = 120s;
