// Copyright (C) 2026 The Artificer of Ciphers, LLC. All rights reserved.
// SPDX-License-Identifier: AGPL-3.0-or-later

package compose

import (
	"github.com/darkpipe/darkpipe/deploy/setup/pkg/config"
)

const ghcrOwner = "ghcr.io/the-artificer-of-ciphers-llc/darkpipe"

// cloudRelayService returns the cloud relay service configuration
func cloudRelayService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         ghcrOwner + "/cloud-relay:${VERSION:-latest}",
		Profiles:      []string{"cloud-relay"},
		ContainerName: "darkpipe-relay",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		CapAdd: []string{
			"NET_ADMIN",
			"NET_BIND_SERVICE",
			"DAC_OVERRIDE",
			"CHOWN",
			"SETGID",
			"SETUID",
			"KILL",
		},
		ReadOnly: true,
		Tmpfs: []string{
			"/etc/postfix",
			"/var/lib/postfix",
			"/tmp",
			"/run",
			"/var/run",
		},
		Ports: []string{"25:25"},
		Environment: map[string]string{
			"RELAY_HOSTNAME":                 cfg.RelayHostname,
			"RELAY_DOMAIN":                   cfg.MailDomain,
			"RELAY_LISTEN_ADDR":              "127.0.0.1:10025",
			"RELAY_TRANSPORT":                cfg.Transport,
			"RELAY_HOME_ADDR":                "10.8.0.2:25",
			"RELAY_MAX_MESSAGE_BYTES":        "52428800",
			"RELAY_STRICT_MODE":              boolToString(cfg.StrictMode),
			"RELAY_EPHEMERAL_CHECK_INTERVAL": "60",
			"RELAY_QUEUE_ENABLED":            boolToString(cfg.QueueEnabled),
			"RELAY_QUEUE_KEY_PATH":           "/data/queue-keys/identity",
			"RELAY_QUEUE_SNAPSHOT_PATH":      "/data/queue-state/snapshot.json",
		},
		Volumes: []string{
			"postfix-queue:/var/spool/postfix",
			"certbot-etc:/etc/letsencrypt:ro",
			"queue-data:/data",
		},
		Devices:  []string{"/dev/net/tun"},
		Networks: []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "256M",
				},
				Reservations: &ComposeResourceLimits{
					Memory: "128M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:        []string{"CMD", "nc", "-z", "localhost", "25"},
			Interval:    "30s",
			Timeout:     "5s",
			Retries:     3,
			StartPeriod: "15s",
		},
	}
}

// stalwartService returns the Stalwart mail server service configuration
func stalwartService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         ghcrOwner + "/home-stalwart:${VERSION:-latest}",
		Profiles:      []string{"home-device"},
		ContainerName: "stalwart",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		CapAdd:        []string{"NET_BIND_SERVICE"},
		ReadOnly:      true,
		Tmpfs:         []string{"/tmp", "/run"},
		Ports:         []string{"25:25", "587:587", "993:993", "8081:8080"}, // host 8081: host 8080 is used by webmail
		Environment: map[string]string{
			"MAIL_DOMAIN":         cfg.MailDomain,
			"MAIL_HOSTNAME":       "mail." + cfg.MailDomain,
			"ADMIN_EMAIL":         cfg.AdminEmail,
			"ADMIN_PASSWORD_FILE": "/run/secrets/admin_password",
		},
		// Stalwart 1.x keeps mail and all settings in its data store. The
		// image applies DarkPipe's settings to it when the container starts.
		Volumes: []string{
			"mail-data:/var/lib/stalwart",
		},
		// Stalwart looks up the rspamd milter once at startup; wait for rspamd
		// to be healthy before starting so spam filtering and DKIM are active.
		DependsOn: ComposeDependsOn{
			Conditions: map[string]ComposeDependsOnCondition{
				"rspamd": {Condition: "service_healthy"},
			},
		},
		Secrets:  []string{"admin_password"},
		Networks: []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "512M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:        []string{"CMD", "curl", "--silent", "--fail", "http://127.0.0.1:8080/healthz/live"},
			Interval:    "30s",
			Timeout:     "10s",
			Retries:     3,
			StartPeriod: "60s",
		},
	}
}

// maddyService returns the Maddy mail server service configuration
func maddyService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         ghcrOwner + "/home-maddy:${VERSION:-latest}",
		Profiles:      []string{"home-device"},
		ContainerName: "maddy",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		CapAdd:        []string{"NET_BIND_SERVICE"},
		// The DKIM key is owned by _rspamd (uid/gid 11333), mode 0640; Maddy
		// runs as root without CAP_DAC_OVERRIDE and reads it through the group.
		GroupAdd: []string{"11333"},
		ReadOnly: true,
		// /etc/maddy holds the config that entrypoint-wrapper.sh renders.
		Tmpfs: []string{"/tmp", "/run", "/etc/maddy"},
		Ports: []string{"25:25", "587:587", "993:993"},
		Environment: map[string]string{
			"MAIL_DOMAIN":   cfg.MailDomain,
			"MAIL_HOSTNAME": "mail." + cfg.MailDomain,
			"DKIM_SELECTOR": "${DKIM_SELECTOR:-darkpipe}",
		},
		Volumes: []string{
			"./maddy/maddy.conf:/etc/maddy-defaults/maddy.conf:ro",
			"./maddy/aliases:/etc/maddy-defaults/aliases:ro",
			"./maddy/setup-users.sh:/data/setup-users.sh:ro",
			"mail-data:/data",
			"profile-data:/etc/darkpipe-app-passwords:ro",
			"./spam-filter/rspamd/dkim-keys:/etc/darkpipe-dkim:ro",
		},
		Networks: []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "512M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:     []string{"CMD", "nc", "-z", "localhost", "25"},
			Interval: "30s",
			Timeout:  "10s",
			Retries:  3,
		},
	}
}

// postfixDovecotService returns the Postfix+Dovecot mail server service configuration
func postfixDovecotService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         ghcrOwner + "/home-postfix-dovecot:${VERSION:-latest}",
		Profiles:      []string{"home-device"},
		ContainerName: "postfix-dovecot",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		CapAdd: []string{
			"NET_BIND_SERVICE",
			"DAC_OVERRIDE",
			"CHOWN",
			"SETGID",
			"SETUID",
			"KILL",
		},
		ReadOnly: true,
		Tmpfs: []string{
			"/tmp",
			"/run",
			"/var/spool/postfix",
			"/var/lib/postfix",
			"/etc/postfix",
			"/etc/dovecot",
			"/etc/ssl/mail",
		},
		Ports: []string{"25:25", "587:587", "993:993"},
		Environment: map[string]string{
			"MAIL_DOMAIN":         cfg.MailDomain,
			"MAIL_HOSTNAME":       "mail." + cfg.MailDomain,
			"ADMIN_EMAIL":         cfg.AdminEmail,
			"ADMIN_PASSWORD_FILE": "/run/secrets/admin_password",
			"VIRTUAL_DOMAINS":     "${VIRTUAL_DOMAINS:-" + cfg.MailDomain + "}",
		},
		Volumes: []string{
			"./postfix-dovecot/postfix/vmailbox:/etc/darkpipe-config/vmailbox:ro",
			"./postfix-dovecot/postfix/virtual:/etc/darkpipe-config/virtual:ro",
			"./postfix-dovecot/dovecot/users:/etc/darkpipe-config/dovecot-users:ro",
			"mail-data:/var/mail/vhosts",
			"mail-config:/etc/postfix-dovecot",
			"profile-data:/etc/darkpipe-app-passwords:ro",
		},
		Secrets:  []string{"admin_password"},
		Networks: []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "512M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:     []string{"CMD", "nc", "-z", "localhost", "25"},
			Interval: "30s",
			Timeout:  "10s",
			Retries:  3,
		},
	}
}

// roundcubeService returns the Roundcube webmail service configuration
func roundcubeService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         "roundcube/roundcubemail:latest",
		Profiles:      []string{"home-device"},
		ContainerName: "roundcube",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		// The image's startup script edits its own config files, sets file
		// owners and drops to an unprivileged user, so it needs a writable root
		// filesystem and these capabilities.
		CapAdd: []string{"CHOWN", "DAC_OVERRIDE", "SETGID", "SETUID"},
		Tmpfs:  []string{"/tmp", "/run", "/var/tmp"},
		Ports:  []string{"8080:80"},
		Environment: map[string]string{
			"ROUNDCUBEMAIL_DB_TYPE":             "sqlite",
			"ROUNDCUBEMAIL_UPLOAD_MAX_FILESIZE": "25M",
			"ROUNDCUBEMAIL_DES_KEY":             "${ROUNDCUBEMAIL_DES_KEY:-CHANGE_THIS_24CHAR_KEY!!}",
		},
		Volumes: []string{
			"./webmail/roundcube/config.inc.php:/var/roundcube/config/config.inc.php:ro",
			"roundcube-data:/var/roundcube/db",
		},
		ExtraHosts: []string{"mail-server:host-gateway"},
		Networks:   []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "256M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:     []string{"CMD-SHELL", "curl -f http://localhost/ || exit 1"},
			Interval: "30s",
			Timeout:  "10s",
			Retries:  3,
		},
	}
}

// snappymailService returns the SnappyMail webmail service configuration
func snappymailService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         "djmaze/snappymail:latest",
		Profiles:      []string{"home-device"},
		ContainerName: "snappymail",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		// The image's startup script edits its own config files, sets file
		// owners and drops to an unprivileged user, so it needs a writable root
		// filesystem and these capabilities.
		CapAdd: []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"},
		Tmpfs:  []string{"/tmp", "/run"},
		Ports:  []string{"8080:8888"},
		Environment: map[string]string{
			"UPLOAD_MAX_SIZE": "25M",
			"LOG_TO_STDOUT":   "true",
			"MEMORY_LIMIT":    "128M",
		},
		Volumes: []string{
			"snappymail-data:/var/lib/snappymail",
			"./webmail/snappymail/domains/default.json:/etc/darkpipe/snappymail-default-domain.json:ro",
		},
		// Copied on each start: the startup script changes the owner of
		// everything under /var/lib/snappymail and stops on a read-only file.
		Command: []string{
			"/bin/sh",
			"-c",
			`d=/var/lib/snappymail/_data_/_default_/domains && mkdir -p "$$d" && cp /etc/darkpipe/snappymail-default-domain.json "$$d/default.json" && exec /entrypoint.sh`,
		},
		ExtraHosts: []string{"mail-server:host-gateway"},
		Networks:   []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "128M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:     []string{"CMD-SHELL", "wget --quiet --tries=1 --spider http://localhost:8888/ || exit 1"},
			Interval: "30s",
			Timeout:  "10s",
			Retries:  3,
		},
	}
}

// radicaleService returns the Radicale CalDAV/CardDAV service configuration
func radicaleService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         "tomsquest/docker-radicale:latest",
		Profiles:      []string{"home-device"},
		ContainerName: "radicale",
		Restart:       "unless-stopped",
		Init:          true,
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		CapAdd:        []string{"CHOWN", "DAC_OVERRIDE", "SETGID", "SETUID"},
		ReadOnly:      true,
		Tmpfs:         []string{"/tmp"},
		Ports:         []string{"5232:5232"},
		Environment: map[string]string{
			"RADICALE_CONFIG": "/config/config",
		},
		Volumes: []string{
			"./caldav-carddav/radicale/config:/config:ro",
			"./caldav-carddav/radicale/rights:/etc/radicale/rights:ro",
			"./caldav-carddav/radicale/users:/etc/radicale/users:ro",
			"radicale-data:/data/collections",
		},
		Networks: []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "128M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:     []string{"CMD-SHELL", "curl -f http://localhost:5232/.web/ || exit 1"},
			Interval: "30s",
			Timeout:  "10s",
			Retries:  3,
		},
	}
}

// rspamdHealthcheck runs in the Rspamd image, which has bash but no nc.
// It asks the milter proxy (11332) and the normal worker (11333) for /ping;
// both answer "pong". A bare connect to 11332 would log a milter error.
// "$$" is how a compose file spells a literal "$".
const rspamdHealthcheck = `bash -c 'for p in 11332 11333; do exec 3<>/dev/tcp/127.0.0.1/$$p && printf "GET /ping HTTP/1.0\r\n\r\n" >&3 && grep -q pong <&3 || exit 1; done'`

// rspamdService returns the Rspamd spam filter service configuration
func rspamdService() *ComposeService {
	return &ComposeService{
		Image:         "rspamd/rspamd:latest",
		Profiles:      []string{"home-device"},
		ContainerName: "rspamd",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		ReadOnly:      true,
		Tmpfs:         []string{"/tmp", "/run"},
		Ports: []string{"127.0.0.1:11334:11334"},
		Environment: map[string]string{
			"DKIM_SELECTOR":              "${DKIM_SELECTOR:-darkpipe}",
			"RSPAMD_CONTROLLER_PASSWORD": "${RSPAMD_CONTROLLER_PASSWORD:-}",
		},
		Command: []string{
			"/bin/sh",
			"-c",
			`printf "selector = \"%s\";\n" "${DKIM_SELECTOR:-darkpipe}" > /tmp/dkim_selector.inc && if [ -n "$$RSPAMD_CONTROLLER_PASSWORD" ]; then pw_hash=$$(rspamadm pw -q -p "$$RSPAMD_CONTROLLER_PASSWORD" 2>/dev/null || printf "%s" "$$RSPAMD_CONTROLLER_PASSWORD"); printf "password = \"%s\";\nenable_password = \"%s\";\n" "$$pw_hash" "$$pw_hash" > /tmp/worker-controller.inc; else rm -f /tmp/worker-controller.inc; fi && exec /usr/bin/rspamd -f`,
		},
		Volumes: []string{
			"./spam-filter/rspamd/local.d:/etc/rspamd/local.d:ro",
			"./spam-filter/rspamd/override.d:/etc/rspamd/override.d:ro",
			"rspamd-data:/var/lib/rspamd",
			"./spam-filter/rspamd/dkim-keys:/var/lib/rspamd/dkim:ro",
		},
		DependsOn: ComposeDependsOn{Services: []string{"redis"}},
		Networks:  []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "256M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			// The Rspamd image has no nc; see rspamdHealthcheck.
			Test:     []string{"CMD-SHELL", rspamdHealthcheck},
			Interval: "30s",
			Timeout:  "10s",
			Retries:  3,
		},
	}
}

// redisService returns the Redis service configuration
func redisService() *ComposeService {
	return &ComposeService{
		Image:         "redis:alpine",
		Profiles:      []string{"home-device"},
		ContainerName: "redis",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		ReadOnly:      true,
		Tmpfs:         []string{"/tmp"},
		Command:       []string{"redis-server", "/usr/local/etc/redis/redis.conf"},
		Volumes: []string{
			"./spam-filter/redis/redis.conf:/usr/local/etc/redis/redis.conf:ro",
			"redis-data:/data",
		},
		Networks: []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "64M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:     []string{"CMD", "redis-cli", "ping"},
			Interval: "30s",
			Timeout:  "10s",
			Retries:  3,
		},
	}
}

// caddyService returns the Caddy reverse proxy service configuration
func caddyService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         "caddy:2-alpine",
		Profiles:      []string{"cloud-relay"},
		ContainerName: "caddy",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		CapAdd:        []string{"NET_BIND_SERVICE"},
		ReadOnly:      true,
		Tmpfs:         []string{"/tmp", "/run"},
		Ports:         []string{"80:80", "443:443", "443:443/udp"},
		Environment: map[string]string{
			"HOME_DEVICE_IP":       "${HOME_DEVICE_IP:-10.8.0.2}",
			"WEBMAIL_DOMAINS":      "mail." + cfg.MailDomain,
			"AUTOCONFIG_DOMAINS":   "autoconfig." + cfg.MailDomain,
			"AUTODISCOVER_DOMAINS": "autodiscover." + cfg.MailDomain,
			"ADMIN_USER":           "${ADMIN_USER:-admin}",
			"ADMIN_PASSWORD_HASH":  "${ADMIN_PASSWORD_HASH:-}",
		},
		Volumes: []string{
			"./caddy/Caddyfile:/etc/caddy/Caddyfile:ro",
			"caddy-data:/data",
			"caddy-config:/config",
			"caddy-logs:/var/log/caddy",
		},
		Networks: []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "128M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:     []string{"CMD-SHELL", "wget --quiet --tries=1 --spider http://localhost:2019/config/ || exit 1"},
			Interval: "30s",
			Timeout:  "10s",
			Retries:  3,
		},
	}
}

// profileServerService returns the device onboarding profile server service configuration
func profileServerService(cfg *config.Config) *ComposeService {
	return &ComposeService{
		Image:         ghcrOwner + "/home-profile-server:${VERSION:-latest}",
		Profiles:      []string{"home-device"},
		ContainerName: "profile-server",
		Restart:       "unless-stopped",
		SecurityOpt:   []string{"no-new-privileges:true"},
		CapDrop:       []string{"ALL"},
		ReadOnly:      true,
		Tmpfs:         []string{"/tmp"},
		Ports:         []string{"8090:8090"},
		Environment: map[string]string{
			"PROFILE_SERVER_PORT":     "8090",
			"MAIL_DOMAIN":             cfg.MailDomain,
			"MAIL_HOSTNAME":           "mail." + cfg.MailDomain,
			"PUBLIC_BASE_URL":         "${PUBLIC_BASE_URL:-}",
			"WEBMAIL_DOMAIN":          "${WEBMAIL_DOMAIN:-}",
			"MAIL_SERVER_TYPE":        cfg.MailServer,
			"MAIL_SERVER_HOST":        "${MAIL_SERVER_HOST:-" + cfg.MailServer + "}",
			"CALDAV_URL":              "${CALDAV_URL:-}",
			"CARDDAV_URL":             "${CARDDAV_URL:-}",
			"ADMIN_USER":              cfg.AdminEmail,
			"ADMIN_PASSWORD":          "${ADMIN_PASSWORD:-changeme}",
			"STALWART_ADMIN_USER":     cfg.AdminEmail,
			"STALWART_ADMIN_PASSWORD": "${ADMIN_PASSWORD:-changeme}",
			"MONITOR_ALERT_EMAIL":     "${MONITOR_ALERT_EMAIL:-}",
			"MONITOR_WEBHOOK_URL":     "${MONITOR_WEBHOOK_URL:-}",
			"MONITOR_HEALTHCHECK_URL": "${MONITOR_HEALTHCHECK_URL:-}",
			"MONITOR_CLI_ALERT_PATH":  "/data/monitoring/cli-alerts.json",
			"MONITOR_LOG_PATH":        "${MONITOR_LOG_PATH:-/var/log/mail/mail.log}",
			"MONITOR_CERT_PATHS":      "${MONITOR_CERT_PATHS:-}",
		},
		Volumes: []string{
			"profile-data:/data",
			"monitoring-data:/data/monitoring",
			"mail-logs:/var/log/mail:ro",
			"mail-config:/etc/ssl/mail:ro",
		},
		Networks: []string{"darkpipe"},
		Deploy: &ComposeDeploy{
			Resources: &ComposeResources{
				Limits: &ComposeResourceLimits{
					Memory: "64M",
				},
			},
		},
		HealthCheck: &ComposeHealthCheck{
			Test:        []string{"CMD-SHELL", "wget --quiet --tries=1 --spider http://localhost:8090/health/live || exit 1"},
			Interval:    "30s",
			Timeout:     "5s",
			Retries:     3,
			StartPeriod: "10s",
		},
	}
}

// boolToString converts a boolean to a string
func boolToString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
