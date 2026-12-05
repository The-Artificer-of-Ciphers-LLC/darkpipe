# Rspamd controller (web UI) settings, merged into the image's defaults.
# The rest of the controller setup is in override.d/worker-controller.inc.
#
# Refuse client-named message sources (the File, Path and Shm request headers).
# Neither the controller password nor secure_ip authorizes this, so without it
# any client let in to port 11334 could make Rspamd read files that the _rspamd
# user can read, such as the DKIM private keys in /var/lib/rspamd/dkim.
# It lives in local.d so deployments that mount only local.d get it too.
# Available since Rspamd 4.1.5; the default becomes false in the next major release.
allow_file_and_shm_inputs = false;
