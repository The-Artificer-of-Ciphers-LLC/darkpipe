# Rspamd scanner worker (normal) settings, merged into the image's defaults.
#
# The worker listens on *:11333 inside the container, so anything on the
# darkpipe Docker network can reach it. Refuse client-named message sources
# (the File, Path and Shm request headers) so a neighbouring container cannot
# make Rspamd read files that the _rspamd user can read, such as the DKIM
# private keys in /var/lib/rspamd/dkim. Mail is always sent in the request body.
# Available since Rspamd 4.1.5; the default becomes false in the next major release.
allow_file_and_shm_inputs = false;
