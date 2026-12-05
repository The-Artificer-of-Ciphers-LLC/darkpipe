# Rspamd milter proxy worker settings, merged into the image's defaults.
#
# The proxy listens on *:11332 inside the container and is the milter that the
# mail servers connect to over the darkpipe Docker network. Refuse client-named
# message sources (the File, Path and Shm request headers) so a neighbouring
# container cannot make Rspamd read files that the _rspamd user can read, such
# as the DKIM private keys in /var/lib/rspamd/dkim. Milter traffic is not affected.
# Available since Rspamd 4.1.5; the default becomes false in the next major release.
allow_file_and_shm_inputs = false;
