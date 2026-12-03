# Rspamd web UI controller configuration
# Access at http://127.0.0.1:11334 (bound to localhost only in docker-compose.yml)

# Restrict unauthenticated controller access to localhost by default.
# Do NOT ship a hardcoded default password; set RSPAMD_CONTROLLER_PASSWORD in
# the environment to enable password authentication via /tmp/worker-controller.inc.
secure_ip = ["127.0.0.1", "::1"];

# Optional runtime password configuration generated from RSPAMD_CONTROLLER_PASSWORD
.include(try=true, priority=5) "/tmp/worker-controller.inc"

# Bind on port 11334 inside container (host port mapping is restricted to 127.0.0.1:11334)
bind_socket = "*:11334";
