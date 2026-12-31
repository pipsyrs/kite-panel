// Package wpkit holds what the agent and the connector plugin share to manage a WordPress.
package wpkit

// The PHP parts expect kp_env (a setting of the task), kp_text (plain text), kp_fail and kp_done
// (the end of the task) from whoever runs them inside a loaded WordPress.

// InfoPHP reports versions, plugins, themes, administrators and tables.
const InfoPHP = `
if (kp_env('KP_REFRESH') || kp_env('KP_FLUSH')) wp_cache_flush();
if (kp_env('KP_REFRESH')) {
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
if (!kp_env('KP_NO_TABLES')) foreach ((array) $wpdb->get_results("SHOW TABLE STATUS LIKE '" . esc_sql($wpdb->esc_like($wpdb->base_prefix)) . "%'", ARRAY_A) as $t)
    if (!empty($t['Engine'])) $out['tables'][] = array('name' => substr($t['Name'], strlen($wpdb->base_prefix)), 'rows' => (int) $t['Rows'], 'bytes' => (int) $t['Data_length'] + (int) $t['Index_length']);
kp_done($out);
`

// OpPHP does one change the way WordPress's own plugin and theme pages do.
const OpPHP = `
require_once ABSPATH . 'wp-admin/includes/class-wp-upgrader.php';
require_once ABSPATH . 'wp-admin/includes/plugin-install.php';
$do = kp_env('KP_DO'); $kind = kp_env('KP_KIND'); $name = kp_env('KP_NAME');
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
    // A check that runs at the same time empties the list for a moment: that is not "up to date".
    for ($i = 0; $i < 3; $i++) {
        wp_version_check(array(), true);
        if ($u = get_core_updates()) break;
        sleep(2);
    }
    if (!$u) kp_fail('wordpress.org did not say which version is the newest: try again in a moment');
    if ($u[0]->response !== 'upgrade') { echo "WordPress is already the newest version\n"; kp_done(); return; }
    echo "Downloading and installing WordPress " . $u[0]->version . ". This can take a few minutes.\n";
    $skin = new Automatic_Upgrader_Skin();
    kp_skin($skin, (new Core_Upgrader($skin))->upgrade($u[0]));
} elseif ($do === 'update') {
    for ($i = 0; $i < 3; $i++) {
        $kind === 'plugin' ? wp_update_plugins() : wp_update_themes();
        $list = get_site_transient($kind === 'plugin' ? 'update_plugins' : 'update_themes');
        if (isset($list->response)) break;
        sleep(2);
    }
    if (!isset($list->response)) kp_fail('wordpress.org did not say which version is the newest: try again in a moment');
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
    if (kp_env('KP_ACTIVATE')) $kind === 'plugin' ? kp_plugin_on($have) : kp_theme_on($have);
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

// DatabasePHP brings the tables to the version of the files.
const DatabasePHP = `
require_once ABSPATH . 'wp-admin/includes/upgrade.php';
global $wp_db_version;
if ((int) get_option('db_version') !== (int) $wp_db_version) { wp_upgrade(); echo "database updated\n"; }
kp_done();
`
