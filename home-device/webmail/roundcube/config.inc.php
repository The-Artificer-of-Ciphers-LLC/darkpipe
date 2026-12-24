<?php
// DarkPipe Roundcube configuration
// IMAP passthrough authentication (mail server is source of truth)

// IMAP server (connects to whichever mail server profile is active)
// All three mail servers (stalwart, maddy, postfix-dovecot) expose IMAP on port 993
$config['imap_host'] = 'ssl://mail-server:993';
$config['imap_conn_options'] = array(
    'ssl' => array(
        'verify_peer' => false,       // Self-signed cert within WireGuard tunnel
        'verify_peer_name' => false,
    ),
);

// SMTP submission for sending
$config['smtp_host'] = 'tls://mail-server:587';
$config['smtp_port'] = 587;
$config['smtp_conn_options'] = array(
    'ssl' => array(
        'verify_peer' => false,
        'verify_peer_name' => false,
    ),
);
$config['smtp_user'] = '%u';         // Use IMAP username
$config['smtp_pass'] = '%p';         // Use IMAP password

// Auto-create user on first IMAP login
$config['auto_create_user'] = true;

// Database: SQLite in /var/roundcube/db, set by the image from
// ROUNDCUBEMAIL_DB_TYPE. Don't set db_dsnw here: the image creates the file as
// root, and a stricter mode than its own leaves Apache unable to open it.

// UI settings
$config['skin'] = 'elastic';         // Mobile-responsive skin (WEB-02)
$config['language'] = null;           // Auto-detect browser language
$config['product_name'] = 'DarkPipe Mail';

// Session settings (avoid timeout frustration - Pitfall 9)
$config['session_lifetime'] = 60;     // 60 minutes inactivity timeout
$config['refresh_interval'] = 60;     // Auto-refresh every 60 seconds (keeps session alive)

// Identity
$config['identities_level'] = 0;     // User can edit all identity fields

// Upload/message limits
$config['upload_max_filesize'] = '25M';
$config['max_message_size'] = '25M';

// Plugins (minimal set - avoid Pitfall 7)
$config['plugins'] = array(
    'archive',                         // Archive button
    'zipdownload',                     // Download attachments as zip
);

// Security
$config['ip_check'] = false;          // Behind reverse proxy, IP changes
$config['use_https'] = true;          // Force HTTPS (Caddy terminates TLS)
$des_key = getenv('ROUNDCUBEMAIL_DES_KEY');
if (!$des_key || strlen($des_key) !== 24) {
    error_log('WARNING: ROUNDCUBEMAIL_DES_KEY is not set or not 24 characters; using insecure fallback key');
    $des_key = 'CHANGE_THIS_24CHAR_KEY!!'; // 24-char fallback (set ROUNDCUBEMAIL_DES_KEY in .env)
}
$config['des_key'] = $des_key;         // 24-char encryption key for session
