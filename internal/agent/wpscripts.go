package agent

// The PHP side of WP Toolkit. Every script starts with wpBootPHP and ends with kp_done.

// wpBootPHP loads WordPress as its own admin pages do. With KP_SAFE it leaves the plugins and
// the theme out. A plugin that ends the script early must not look like success.
const wpBootPHP = `
error_reporting(E_ERROR | E_PARSE | E_CORE_ERROR | E_COMPILE_ERROR | E_USER_ERROR);
set_time_limit(0);
$kp_done = false;
register_shutdown_function(function () {
    if (!$GLOBALS['kp_done']) { fwrite(STDERR, "WordPress stopped before the task was done\n"); exit(1); }
});
function kp_fail($m) { $GLOBALS['kp_done'] = true; fwrite(STDERR, trim(kp_text($m)) . "\n"); exit(1); }
function kp_text($m) { return html_entity_decode(strip_tags((string) $m), ENT_QUOTES, 'UTF-8'); }
function kp_done($x = null) {
    $GLOBALS['kp_done'] = true;
    if ($x !== null) echo "\nKP-RESULT:" . json_encode($x, JSON_INVALID_UTF8_SUBSTITUTE | JSON_UNESCAPED_SLASHES) . "\n";
}
$_SERVER['HTTP_HOST'] = $_SERVER['SERVER_NAME'] = getenv('KP_HOST');
$_SERVER['REQUEST_URI'] = '/wp-admin/index.php'; $_SERVER['PHP_SELF'] = $_SERVER['SCRIPT_NAME'] = '/wp-admin/index.php';
$_SERVER['REQUEST_METHOD'] = 'GET'; $_SERVER['SERVER_PROTOCOL'] = 'HTTP/1.1'; $_SERVER['REMOTE_ADDR'] = '127.0.0.1';
$_SERVER['HTTP_USER_AGENT'] = 'KitePanel';
if (getenv('KP_HTTPS')) { $_SERVER['HTTPS'] = 'on'; $_SERVER['SERVER_PORT'] = '443'; } else { $_SERVER['SERVER_PORT'] = '80'; }
define('FS_METHOD', 'direct');
define('DISABLE_WP_CRON', true);
define('WP_ADMIN', true);
if (getenv('KP_SAFE')) define('WP_INSTALLING', true);
if (!chdir(getenv('KP_DIR'))) kp_fail('the WordPress folder cannot be opened');
require './wp-load.php';
if (getenv('KP_SAFE')) wp_installing(false);
require_once ABSPATH . 'wp-admin/includes/admin.php';
`

const wpInfoPHP = `
if (getenv('KP_REFRESH') || getenv('KP_FLUSH')) wp_cache_flush();
if (getenv('KP_REFRESH')) {
    wp_clean_update_cache();
    wp_version_check(array(), true);
    wp_update_plugins();
    wp_update_themes();
}
function kp_new($r, &$i) {
    $r = (array) $r;
    if (empty($r['new_version'])) return;
    $i['new'] = (string) $r['new_version'];
    if (!empty($r['requires_php']) && !is_php_version_compatible($r['requires_php'])) $i['needs_php'] = (string) $r['requires_php'];
}
global $wpdb;
$out = array('url' => get_option('siteurl'), 'title' => kp_text(get_option('blogname')), 'prefix' => $wpdb->base_prefix, 'db' => DB_NAME,
    'multisite' => is_multisite(), 'plugins' => array(), 'themes' => array(), 'admins' => array(), 'tables' => array());
$core = get_core_updates();
if ($core && isset($core[0]->response) && $core[0]->response === 'upgrade') $out['new'] = (string) $core[0]->version;
$up = get_site_transient('update_plugins');
foreach (get_plugins() as $f => $p) {
    $i = array('name' => $f, 'title' => kp_text($p['Name']), 'version' => (string) $p['Version'], 'active' => is_plugin_active($f));
    if (isset($up->response[$f])) kp_new($up->response[$f], $i);
    $out['plugins'][] = $i;
}
$up = get_site_transient('update_themes');
foreach (wp_get_themes() as $f => $t) {
    $i = array('name' => (string) $f, 'title' => kp_text($t->get('Name')), 'version' => (string) $t->get('Version'),
        'active' => get_stylesheet() === (string) $f, 'parent' => get_template() === (string) $f && get_stylesheet() !== (string) $f);
    if (isset($up->response[$f])) kp_new($up->response[$f], $i);
    $out['themes'][] = $i;
}
foreach (get_users(array('role' => 'administrator', 'number' => 50, 'orderby' => 'ID', 'fields' => array('ID', 'user_login'))) as $u)
    $out['admins'][] = array('id' => (int) $u->ID, 'login' => $u->user_login);
foreach ((array) $wpdb->get_results("SHOW TABLE STATUS LIKE '" . esc_sql($wpdb->esc_like($wpdb->base_prefix)) . "%'", ARRAY_A) as $t)
    if (!empty($t['Engine'])) $out['tables'][] = array('name' => substr($t['Name'], strlen($wpdb->base_prefix)), 'rows' => (int) $t['Rows'], 'bytes' => (int) $t['Data_length'] + (int) $t['Index_length']);
kp_done($out);
`

// wpAdminPHP picks the administrator: the one asked for, or the first.
const wpAdminPHP = `
$id = (int) getenv('KP_USER');
if (!$id) {
    $l = get_users(array('role' => 'administrator', 'number' => 1, 'orderby' => 'ID', 'fields' => 'ID'));
    $id = $l ? (int) $l[0] : 0;
}
$u = $id ? get_userdata($id) : false;
if (!$u || !in_array('administrator', (array) $u->roles, true)) kp_fail('this WordPress has no such administrator');
`

const wpPasswordPHP = `
wp_set_password(getenv('KP_PASS'), $u->ID);
WP_Session_Tokens::get_instance($u->ID)->destroy_all();
kp_done(array('id' => (int) $u->ID, 'login' => $u->user_login));
`

const wpLoginInfoPHP = `
kp_done(array('id' => (int) $u->ID, 'url' => get_option('siteurl')));
`

const wpLoginPagePHP = `<?php
// KitePanel: signs an administrator in once, then it is gone.
$t = isset($_GET['t']) && is_string($_GET['t']) ? $_GET['t'] : '';
$ok = unlink(__FILE__) && time() < %UNTIL% && hash_equals('%HASH%', hash('sha256', $t));
header('Cache-Control: no-store');
header('Referrer-Policy: no-referrer');
header('X-Robots-Tag: noindex');
if ($ok) {
    unset($t, $_GET['t'], $_REQUEST['t']);
    require __DIR__ . '/wp-load.php';
    if (user_can(%USER%, 'manage_options')) {
        wp_set_auth_cookie(%USER%, false);
        nocache_headers();
        wp_safe_redirect(admin_url());
        exit;
    }
}
http_response_code(403);
header('Content-Type: text/plain; charset=utf-8');
echo "This link has expired. Open WordPress again from the panel.\n";
`

// wpOpPHP does one change the way WordPress's own plugin and theme pages do.
const wpOpPHP = `
require_once ABSPATH . 'wp-admin/includes/class-wp-upgrader.php';
require_once ABSPATH . 'wp-admin/includes/plugin-install.php';
$do = getenv('KP_DO'); $kind = getenv('KP_KIND'); $name = getenv('KP_NAME');
function kp_check($r) { if (is_wp_error($r)) kp_fail($r->get_error_message()); return $r; }
function kp_skin($skin, $r) {
    foreach ($skin->get_upgrade_messages() as $m) { $m = trim(kp_text($m)); if ($m !== '') echo $m . "\n"; }
    kp_check($r);
    if ($skin instanceof WP_Ajax_Upgrader_Skin && $skin->get_errors()->has_errors()) kp_fail($skin->get_error_messages());
    if (!$r) kp_fail('WordPress could not write the files');
}
function kp_plugin_on($f) {
    if (is_plugin_active($f)) { echo "already active\n"; return; }
    kp_check(activate_plugin($f, '', is_multisite()));
    echo "activated\n";
}
function kp_theme_on($n) {
    $t = wp_get_theme($n);
    if (!$t->exists() || $t->errors()) kp_fail('this theme is missing or damaged');
    kp_check(validate_theme_requirements($n));
    if (is_multisite()) WP_Theme::network_enable_theme($n);
    switch_theme($n);
    echo "activated\n";
}
function kp_plugin_file($slug) {
    foreach (get_plugins() as $f => $_) if (dirname($f) === $slug || $f === $slug . '.php') return $f;
    return '';
}
if ($kind === 'core') {
    wp_version_check(array(), true);
    $u = get_core_updates();
    if (!$u || $u[0]->response !== 'upgrade') { echo "WordPress is already the newest version\n"; kp_done(); return; }
    echo "Downloading and installing WordPress " . $u[0]->version . ". This can take a few minutes.\n";
    $skin = new Automatic_Upgrader_Skin();
    kp_skin($skin, (new Core_Upgrader($skin))->upgrade($u[0]));
} elseif ($do === 'update') {
    if ($kind === 'plugin') { wp_update_plugins(); $list = get_site_transient('update_plugins'); }
    else { wp_update_themes(); $list = get_site_transient('update_themes'); }
    if (empty($list->response[$name])) { echo "already the newest version\n"; kp_done(); return; }
    $skin = new WP_Ajax_Upgrader_Skin();
    $up = $kind === 'plugin' ? new Plugin_Upgrader($skin) : new Theme_Upgrader($skin);
    $r = $up->bulk_upgrade(array($name));
    if (is_wp_error($skin->result)) kp_check($skin->result);
    kp_skin($skin, is_array($r) ? (isset($r[$name]) ? $r[$name] : false) : $r);
} elseif ($do === 'install') {
    $have = $kind === 'plugin' ? kp_plugin_file($name) : (wp_get_theme($name)->exists() ? $name : '');
    if ($have) {
        echo "already installed\n";
    } else {
        $api = $kind === 'plugin' ? plugins_api('plugin_information', array('slug' => $name, 'fields' => array('sections' => false)))
            : themes_api('theme_information', array('slug' => $name, 'fields' => array('sections' => false)));
        kp_check($api);
        if (empty($api->download_link) || strpos($api->download_link, 'https://downloads.wordpress.org/') !== 0) kp_fail('wordpress.org has no download for this');
        $skin = new WP_Ajax_Upgrader_Skin();
        $up = $kind === 'plugin' ? new Plugin_Upgrader($skin) : new Theme_Upgrader($skin);
        $r = $up->install($api->download_link);
        if (is_wp_error($skin->result)) kp_check($skin->result);
        kp_skin($skin, $r);
        $have = $kind === 'plugin' ? $up->plugin_info() : $name;
        wp_clean_plugins_cache(false);
        wp_clean_themes_cache(false);
    }
    if (getenv('KP_ACTIVATE')) $kind === 'plugin' ? kp_plugin_on($have) : kp_theme_on($have);
} elseif ($kind === 'plugin') {
    $all = get_plugins();
    if (!isset($all[$name])) kp_fail('this plugin is not installed');
    if ($do === 'activate') kp_plugin_on($name);
    else {
        if (is_plugin_active($name)) { deactivate_plugins($name); echo "deactivated\n"; }
        if ($do === 'delete') {
            if (!kp_check(delete_plugins(array($name)))) kp_fail('WordPress could not delete the files');
            echo "deleted\n";
        }
    }
} else {
    if (!wp_get_theme($name)->exists()) kp_fail('this theme is not installed');
    if ($do === 'activate') kp_theme_on($name);
    else {
        if (get_stylesheet() === $name || get_template() === $name) kp_fail('this theme is in use: activate another one first');
        if (!kp_check(delete_theme($name))) kp_fail('WordPress could not delete the files');
        echo "deleted\n";
    }
}
kp_done();
`

// wpDatabasePHP brings the tables to the version of the files.
const wpDatabasePHP = `
require_once ABSPATH . 'wp-admin/includes/upgrade.php';
global $wp_db_version;
if ((int) get_option('db_version') !== (int) $wp_db_version) { wp_upgrade(); echo "database updated\n"; }
kp_done();
`

const wpPathsPHP = `
kp_done(array('plugins' => WP_PLUGIN_DIR, 'themes' => get_theme_root()));
`

// The two ends of a table copy talk in length-prefixed serialized arrays. SHORTINIT gives the
// database connection of wp-config.php without any plugin, so each end works with the rights of
// its own website.
const wpPipePHP = `
error_reporting(E_ERROR | E_PARSE | E_CORE_ERROR | E_COMPILE_ERROR | E_USER_ERROR);
set_time_limit(0);
$_SERVER['HTTP_HOST'] = $_SERVER['SERVER_NAME'] = getenv('KP_HOST');
$_SERVER['REQUEST_URI'] = '/'; $_SERVER['REQUEST_METHOD'] = 'GET'; $_SERVER['SERVER_PROTOCOL'] = 'HTTP/1.1';
define('SHORTINIT', true);
ob_start();
if (!chdir(getenv('KP_DIR'))) exit(1);
require './wp-load.php';
while (ob_get_level()) ob_end_clean();
mysqli_report(MYSQLI_REPORT_ERROR | MYSQLI_REPORT_STRICT);
$db = $wpdb->dbh;
if (!$db instanceof mysqli) { fwrite(STDERR, "this WordPress does not use MySQL directly\n"); exit(1); }
$db->set_charset('utf8mb4');
$prefix = $wpdb->base_prefix;
$q = function ($n) { return '` + "`" + `' . str_replace('` + "`" + `', '` + "``" + `', $n) . '` + "`" + `'; };
`

const wpExportPHP = wpPipePHP + `
function kp_put($x) {
    $s = serialize($x); $s = pack('N', strlen($s)) . $s;
    for ($at = 0, $n = strlen($s); $at < $n; $at += $w) {
        $w = fwrite(STDOUT, substr($s, $at, 65536));
        if (!$w) exit(1);
    }
}
$db->query('SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ');
$db->query('START TRANSACTION WITH CONSISTENT SNAPSHOT');
kp_put(array('prefix' => $prefix));
foreach (json_decode(getenv('KP_TABLES'), true) as $name) {
    $t = $q($prefix . $name);
    $create = $db->query("SHOW CREATE TABLE $t")->fetch_row();
    $cols = array(); $bin = array();
    foreach ($db->query("SHOW COLUMNS FROM $t")->fetch_all(MYSQLI_ASSOC) as $c) {
        if (preg_match('/\b(VIRTUAL|STORED|PERSISTENT)\b/i', $c['Extra'])) continue;
        $cols[] = $c['Field'];
        $bin[] = (bool) preg_match('/^((tiny|medium|long)?blob|(var)?binary)/i', $c['Type']);
    }
    kp_put(array('table' => $name, 'create' => $create[1], 'cols' => $cols, 'bin' => $bin));
    $res = $db->query('SELECT ' . implode(',', array_map($q, $cols)) . " FROM $t", MYSQLI_USE_RESULT);
    $rows = array(); $size = 0;
    while ($r = $res->fetch_row()) {
        $rows[] = $r;
        foreach ($r as $v) $size += strlen((string) $v);
        if ($size > 262144 || count($rows) >= 1000) { kp_put(array('rows' => $rows)); $rows = array(); $size = 0; }
    }
    $res->free();
    if ($rows) kp_put(array('rows' => $rows));
}
kp_put(array('end' => true));
`

// wpImportPHP fills new tables next to the current ones and swaps them in one step at the end:
// a copy that fails leaves the website as it was.
const wpImportPHP = wpPipePHP + wpReplaceFuncs + `
function kp_read($n) {
    $s = '';
    while (strlen($s) < $n) {
        $x = fread(STDIN, min(65536, $n - strlen($s)));
        if ($x === false || $x === '') throw new Exception('the original stopped sending');
        $s .= $x;
    }
    return $s;
}
function kp_get() {
    $n = unpack('N', kp_read(4));
    if ($n[1] > 1073741824) throw new Exception('a row is too large');
    $x = unserialize(kp_read($n[1]), array('allowed_classes' => false));
    if (!is_array($x)) throw new Exception('the original sent something unreadable');
    return $x;
}
$pairs = json_decode(getenv('KP_PAIRS'), true);
$want = json_decode(getenv('KP_TABLES'), true); // the original may be hacked: it does not choose
$run = 'kp' . bin2hex(random_bytes(4));
$tmp = array(); $code = 0;
try {
    $db->query("SET SESSION sql_mode='NO_AUTO_VALUE_ON_ZERO'");
    $db->query('SET SESSION FOREIGN_KEY_CHECKS=0');
    $x = kp_get(); $from = (string) $x['prefix'];
    $x = kp_get();
    while (empty($x['end'])) {
        $name = (string) $x['table'];
        if (!in_array($name, $want, true) || isset($tmp[$name])) throw new Exception('the original sent a table nobody asked for');
        $cols = $x['cols']; $bin = $x['bin'];
        $new = $run . 'n' . count($tmp); $t = $q($new);
        $sql = preg_replace('/^CREATE TABLE ` + "`(?:[^`]|``)+`" + `/', "CREATE TABLE $t", $x['create'], 1, $n);
        if ($n !== 1) throw new Exception("$name is not a table");
        $sql = preg_replace('/,\s*CONSTRAINT ` + "`(?:[^`]|``)+`" + ` FOREIGN KEY[^\n]*?(?=,?\n)/', '', $sql);
        $tmp[$name] = $new;
        $db->query($sql);
        $key = $name === 'options' ? array_search('option_name', $cols, true) : ($name === 'usermeta' ? array_search('meta_key', $cols, true) : false);
        $head = "INSERT INTO $t (" . implode(',', array_map($q, $cols)) . ') VALUES ';
        $buf = ''; $count = 0;
        for ($x = kp_get(); isset($x['rows']); $x = kp_get()) {
            foreach ($x['rows'] as $r) {
                if ($key !== false) {
                    if ($name === 'options' && preg_match('/^_(site_)?transient_/', (string) $r[$key])) continue;
                    if ($name === 'options' && $r[$key] === $from . 'user_roles') $r[$key] = $prefix . 'user_roles';
                    if ($name === 'usermeta' && $from !== '' && strpos((string) $r[$key], $from) === 0) $r[$key] = $prefix . substr($r[$key], strlen($from));
                }
                $v = array();
                foreach ($r as $i => $c) {
                    if ($c === null) $v[] = 'NULL';
                    elseif ($bin[$i]) $v[] = $c === '' ? "''" : '0x' . bin2hex($c);
                    else $v[] = "'" . $db->real_escape_string((string) kp_fix($c, $pairs)) . "'";
                }
                $v = '(' . implode(',', $v) . ')';
                if ($buf !== '' && strlen($buf) + strlen($v) > 1000000) { $db->query($head . $buf); $buf = ''; }
                $buf .= ($buf === '' ? '' : ',') . $v;
                $count++;
            }
        }
        if ($buf !== '') $db->query($head . $buf);
        echo "$name: $count rows\n";
    }
    if (isset($tmp['options'])) { // the website keeps its own address
        foreach (array('siteurl', 'home') as $o) {
            $r = $db->query('SELECT option_value FROM ' . $q($prefix . 'options') . " WHERE option_name = '$o'")->fetch_row();
            if ($r) $db->query('UPDATE ' . $q($tmp['options']) . " SET option_value = '" . $db->real_escape_string((string) $r[0]) . "' WHERE option_name = '$o'");
        }
    }
    $have = array_column($db->query("SHOW FULL TABLES WHERE Table_type = 'BASE TABLE'")->fetch_all(), 0);
    $swap = array(); $old = array();
    foreach ($tmp as $name => $new) {
        if (in_array($prefix . $name, $have, true)) {
            $old[] = $o = $run . 'o' . count($old);
            $swap[] = $q($prefix . $name) . ' TO ' . $q($o);
        }
        $swap[] = $q($new) . ' TO ' . $q($prefix . $name);
    }
    $db->query('RENAME TABLE ' . implode(', ', $swap));
    $tmp = $old; // what is left to remove
    $db->query('DELETE FROM ' . $q($prefix . 'options') . " WHERE option_name = 'rewrite_rules'");
} catch (Throwable $e) {
    fwrite(STDERR, 'the tables were not copied: ' . $e->getMessage() . "\n");
    $code = 1;
}
foreach ($tmp as $t) { try { $db->query('DROP TABLE IF EXISTS ' . $q($t)); } catch (Throwable $e) { fwrite(STDERR, $e->getMessage() . "\n"); $code = 1; } }
exit($code);
`
