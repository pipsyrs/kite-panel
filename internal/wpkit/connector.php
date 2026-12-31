<?php
/**
 * Plugin Name: KitePanel Connector
 * Description: Lets your own KitePanel server manage this website: sign-in, updates, plugins and themes.
 * Version: %VERSION%
 * Requires at least: 5.2
 * Requires PHP: 7.2
 * Author: KitePanel
 * License: MIT
 */
if (!defined('ABSPATH')) exit;

/**
 * Every request of the panel is signed with a key only the panel has; this website keeps the
 * public half. A request works once, for a few minutes and for this website only.
 */
final class KitePanel_Connector {
    const VERSION = '%VERSION%';
    const FILE = 'kitepanel-connector/kitepanel-connector.php';
    const OPTION = 'kitepanel_connector';
    const PREFIX = '_kitepanel_';
    const SKEW = 300;
    public static $args = array();
    private static $op = '';
    private static $done = false;

    public static function boot() {
        // A broken plugin or theme would stop WordPress before our turn, so this comes first.
        if (isset($_POST['action'], $_POST['m']) && $_POST['action'] === 'kitepanel' && defined('DOING_AJAX') && self::peek() === 'undo') self::handle();
        foreach (array('wp_ajax_kitepanel', 'wp_ajax_nopriv_kitepanel') as $h) add_action($h, array(__CLASS__, 'handle'));
        foreach (array('wp_ajax_kitepanel_login', 'wp_ajax_nopriv_kitepanel_login') as $h) add_action($h, array(__CLASS__, 'login'));
        add_action('admin_menu', array(__CLASS__, 'menu'));
        add_action('activated_plugin', array(__CLASS__, 'first'));
        add_filter('plugin_action_links_' . self::FILE, array(__CLASS__, 'links'));
    }

    private static function state() {
        $o = get_option(self::OPTION);
        return is_array($o) ? $o : array();
    }

    private static function save($o) { update_option(self::OPTION, $o, false); }

    /** Loads this plugin before the others. */
    public static function first() {
        $l = (array) get_option('active_plugins');
        $i = array_search(self::FILE, $l, true);
        if ($i) { unset($l[$i]); array_unshift($l, self::FILE); update_option('active_plugins', array_values($l)); }
    }

    /* ---------- Requests of the panel ---------- */

    private static function b64($k) {
        $s = isset($_POST[$k]) && is_string($_POST[$k]) ? base64_decode($_POST[$k], true) : false;
        return $s === false ? '' : $s;
    }

    private static function peek() {
        $d = json_decode(self::b64('m'), true);
        return is_array($d) && isset($d['do']) ? $d['do'] : '';
    }

    /** Answers and ends the request. The mark lets the panel skip what other plugins printed. */
    public static function reply($x) {
        self::$done = true;
        while (ob_get_level()) ob_end_clean();
        if (!headers_sent()) {
            status_header(200);
            header('Content-Type: text/plain; charset=utf-8');
            header('Cache-Control: no-store');
            header('X-Robots-Tag: noindex');
        }
        echo "\nKP-RESULT:" . json_encode($x, JSON_INVALID_UTF8_SUBSTITUTE | JSON_UNESCAPED_SLASHES) . "\n";
        exit;
    }

    /** Ends the task that runs, and keeps its result for a panel that lost the connection. */
    public static function finish($data, $error = '') {
        $r = array('data' => $data, 'error' => (string) $error, 'log' => '');
        if (self::$op !== '') {
            $log = '';
            while (ob_get_level()) $log = ob_get_clean() . $log;
            $r['log'] = substr($log, -60000);
            update_option(self::PREFIX . 'result', array('op' => self::$op, 'state' => 'done') + $r, false);
        }
        self::reply($r);
    }

    private static function refuse($why) { self::reply(array('refused' => $why, 'time' => time())); }

    public static function handle() {
        global $wpdb;
        $m = self::b64('m'); $s = self::b64('s'); $d = json_decode($m, true); $o = self::state();
        if (!is_array($d) || !isset($d['do']) || !is_string($d['do'])) self::refuse('request');
        if ($d['do'] === 'pair') self::pair($d);
        if (empty($o['key'])) self::refuse('disconnected');
        $key = base64_decode($o['key'], true);
        if (strlen($s) !== 64 || strlen($key) !== 32 || !sodium_crypto_sign_verify_detached($s, "kitepanel-connector-v1\n" . $m, $key)) self::refuse('signature');
        if (!isset($d['id'], $d['ts'], $d['nonce']) || !is_string($d['id']) || !hash_equals($o['id'], $d['id'])) self::refuse('signature');
        if (abs(time() - (int) $d['ts']) > self::SKEW) self::refuse('clock');
        if (!is_string($d['nonce']) || !preg_match('/^[a-f0-9]{32}$/', $d['nonce'])) self::refuse('request');
        // Only the first request with a nonce gets past the unique key of the table.
        $wpdb->query($wpdb->prepare("DELETE FROM $wpdb->options WHERE option_name LIKE %s AND CAST(option_value AS UNSIGNED) < %d", $wpdb->esc_like(self::PREFIX . 'n_') . '%', time() - 3 * self::SKEW));
        $n = $wpdb->query($wpdb->prepare("INSERT IGNORE INTO $wpdb->options (option_name, option_value, autoload) VALUES (%s, %s, 'no')", self::PREFIX . 'n_' . $d['nonce'], (string) time()));
        if ($n !== 1) self::refuse('repeated');
        self::$args = isset($d['args']) && is_array($d['args']) ? $d['args'] : array();

        ignore_user_abort(true);
        if (function_exists('set_time_limit')) @set_time_limit(0);
        register_shutdown_function(array(__CLASS__, 'died'));
        ob_start();
        switch ($d['do']) {
            case 'ping': self::finish(array('version' => self::VERSION));
            case 'info': self::info();
            case 'op': case 'database': self::op($d['do'], $d['nonce']);
            case 'result': self::result();
            case 'login': self::link();
            case 'undo': self::undo();
            case 'self': self::replace();
            case 'disconnect':
                delete_option(self::OPTION);
                self::clean();
                require_once ABSPATH . 'wp-admin/includes/plugin.php';
                deactivate_plugins(self::FILE);
                self::finish(true);
        }
        self::refuse('request');
    }

    /** A fatal error, or code that ends the request, still gives the panel an answer. */
    public static function died() {
        if (self::$done) return;
        $e = error_get_last();
        self::finish(null, $e && in_array($e['type'], array(E_ERROR, E_PARSE, E_CORE_ERROR, E_COMPILE_ERROR), true) ? $e['message'] : 'WordPress stopped before the task was done');
    }

    private static function pair($d) {
        $o = self::state();
        $code = isset($d['code']) && is_string($d['code']) ? $d['code'] : '';
        $key = isset($d['key']) && is_string($d['key']) ? base64_decode($d['key'], true) : '';
        if (empty($o['code']) || time() > $o['until'] || !hash_equals($o['code'], hash('sha256', $code))) self::refuse('code');
        if (strlen((string) $key) !== 32) self::refuse('request');
        if (is_multisite()) self::refuse('multisite');
        $id = bin2hex(random_bytes(16));
        self::save(array('id' => $id, 'key' => base64_encode($key), 'panel' => substr(sanitize_text_field(isset($d['panel']) ? (string) $d['panel'] : ''), 0, 200), 'since' => time()));
        self::first();
        self::reply(array('data' => array('id' => $id, 'url' => site_url(), 'version' => self::VERSION), 'error' => ''));
    }

    private static function admin() {
        $l = get_users(array('role' => 'administrator', 'number' => 1, 'orderby' => 'ID', 'fields' => 'ID'));
        return $l ? (int) $l[0] : 0;
    }

    private static function info() {
        self::parts();
        self::$args['KP_NO_TABLES'] = '1';
        kp_part_info();
    }

    private static function op($do, $nonce) {
        self::parts();
        global $wpdb;
        self::$op = $nonce;
        // Held as long as this process lives, so the panel can tell a slow task from a dead one.
        $wpdb->query($wpdb->prepare('SELECT GET_LOCK(%s, 0)', 'kitepanel_' . $nonce));
        update_option(self::PREFIX . 'result', array('op' => $nonce, 'state' => 'run'), false);
        wp_raise_memory_limit('admin');
        wp_set_current_user(self::admin());
        if ($do === 'database') { kp_part_database(); self::finish(null); }
        $name = isset(self::$args['KP_NAME']) ? (string) self::$args['KP_NAME'] : '';
        if ($name === self::FILE || $name === dirname(self::FILE)) kp_fail('this is the connection to the panel: disconnect the website instead');
        kp_part_op();
        self::finish(null);
    }

    private static function result() {
        global $wpdb;
        $op = isset(self::$args['op']) ? (string) self::$args['op'] : '';
        $free = $wpdb->get_var($wpdb->prepare('SELECT IS_FREE_LOCK(%s)', 'kitepanel_' . $op)); // before reading: it may end meanwhile
        wp_cache_delete(self::PREFIX . 'result', 'options');
        $r = get_option(self::PREFIX . 'result');
        if (is_array($r) && $r['state'] === 'run' && $free === '1') $r['state'] = 'dead';
        self::finish(is_array($r) && $r['op'] === $op ? $r : array('state' => 'none'));
    }

    /** Turns a plugin off, or the theme back, by the setting alone. The others are not loaded yet. */
    private static function undo() {
        $a = self::$args;
        if (!empty($a['plugin']) && $a['plugin'] !== self::FILE) update_option('active_plugins', array_values(array_diff((array) get_option('active_plugins'), array((string) $a['plugin']))));
        if (!empty($a['stylesheet']) && !empty($a['template'])) { update_option('stylesheet', (string) $a['stylesheet']); update_option('template', (string) $a['template']); }
        self::finish(true);
    }

    /** Replaces this file with the version of the panel. */
    private static function replace() {
        $php = isset(self::$args['php']) ? base64_decode((string) self::$args['php'], true) : '';
        if (!$php || strpos($php, 'class KitePanel_Connector') === false) self::finish(null, 'the new version is damaged');
        $tmp = __DIR__ . '/.' . bin2hex(random_bytes(8)) . '.tmp';
        if (@file_put_contents($tmp, $php) !== strlen($php) || !@rename($tmp, __FILE__)) { @unlink($tmp); self::finish(null, 'WordPress could not write the files'); }
        if (function_exists('opcache_invalidate')) @opcache_invalidate(__FILE__, true);
        self::finish(true);
    }

    /* ---------- One-time sign-in ---------- */

    private static function link() {
        global $wpdb;
        $id = isset(self::$args['user']) ? (int) self::$args['user'] : 0;
        if (!$id) $id = self::admin();
        $u = $id ? get_userdata($id) : false;
        if (!$u || !in_array('administrator', (array) $u->roles, true)) self::finish(null, 'this WordPress has no such administrator');
        $t = bin2hex(random_bytes(32));
        $wpdb->query($wpdb->prepare("DELETE FROM $wpdb->options WHERE option_name LIKE %s AND CAST(option_value AS UNSIGNED) < %d", $wpdb->esc_like(self::PREFIX . 'l_') . '%', time()));
        $wpdb->query($wpdb->prepare("INSERT INTO $wpdb->options (option_name, option_value, autoload) VALUES (%s, %s, 'no')", self::PREFIX . 'l_' . hash('sha256', $t), (time() + 60) . ':' . $id));
        self::finish(array('url' => admin_url('admin-ajax.php') . '?action=kitepanel_login&t=' . $t));
    }

    public static function login() {
        global $wpdb;
        nocache_headers();
        header('Referrer-Policy: no-referrer');
        $n = self::PREFIX . 'l_' . hash('sha256', isset($_GET['t']) && is_string($_GET['t']) ? $_GET['t'] : '');
        $v = $wpdb->get_var($wpdb->prepare("SELECT option_value FROM $wpdb->options WHERE option_name = %s", $n));
        if ($v && $wpdb->query($wpdb->prepare("DELETE FROM $wpdb->options WHERE option_name = %s", $n)) === 1) {
            list($until, $id) = array_map('intval', explode(':', $v));
            if (time() <= $until && user_can($id, 'manage_options')) {
                wp_set_auth_cookie($id, false, strpos(admin_url(), 'https:') === 0);
                wp_safe_redirect(admin_url());
                exit;
            }
        }
        status_header(403);
        header('Content-Type: text/plain; charset=utf-8');
        echo "This link has expired. Open WordPress again from the panel.\n";
        exit;
    }

    /* ---------- Settings page ---------- */

    public static function links($l) {
        array_unshift($l, '<a href="' . esc_url(admin_url('options-general.php?page=kitepanel')) . '">Connect</a>');
        return $l;
    }

    public static function menu() { add_options_page('KitePanel', 'KitePanel', 'activate_plugins', 'kitepanel', array(__CLASS__, 'page')); }

    public static function page() {
        if (!current_user_can('activate_plugins') || !current_user_can('manage_options')) return;
        $o = self::state(); $code = '';
        if (isset($_POST['kitepanel_do'])) {
            check_admin_referer('kitepanel');
            if ($_POST['kitepanel_do'] === 'code') {
                $c = bin2hex(random_bytes(32));
                $o['code'] = hash('sha256', $c); $o['until'] = time() + 1800;
                self::save($o);
                $code = 'kp1_' . rtrim(strtr(base64_encode(json_encode(array('u' => site_url(), 'c' => $c), JSON_UNESCAPED_SLASHES)), '+/', '-_'), '=');
            } else {
                delete_option(self::OPTION); self::clean(); $o = array();
            }
        }
        echo '<div class="wrap"><h1>KitePanel</h1>';
        if (strpos(site_url(), 'https://') !== 0) echo '<div class="notice notice-error"><p>This website needs HTTPS first: its address must start with https://.</p></div>';
        if (!empty($o['key'])) echo '<p>Connected to <strong>' . esc_html($o['panel']) . '</strong> since ' . esc_html(wp_date(get_option('date_format'), $o['since'])) . '.</p>';
        else echo '<p>Not connected yet. Create a code and paste it in your panel: WP Toolkit, Other servers, Connect website.</p>';
        if ($code) echo '<p><label for="kp-code"><strong>Connection code</strong></label></p><p><textarea id="kp-code" class="large-text code" rows="3" readonly onclick="this.select()">' . esc_textarea($code) . '</textarea></p><p>It works once, for 30 minutes. Whoever has it can manage this website, so do not share it.</p>';
        echo '<form method="post">'; wp_nonce_field('kitepanel');
        echo '<p><button class="button button-primary" name="kitepanel_do" value="code">' . (empty($o['key']) ? 'Create connection code' : 'Connect to another panel') . '</button> ';
        if (!empty($o['key'])) echo '<button class="button" name="kitepanel_do" value="off">Disconnect</button>';
        echo '</p></form></div>';
    }

    public static function clean() {
        global $wpdb;
        $wpdb->query($wpdb->prepare("DELETE FROM $wpdb->options WHERE option_name LIKE %s", $wpdb->esc_like(self::PREFIX) . '%'));
        wp_cache_delete(self::PREFIX . 'result', 'options');
    }

    public static function uninstall() { delete_option(self::OPTION); self::clean(); }

    /** The parts shared with the panel's own server; defined only while a task runs. */
    private static function parts() {
        function kp_env($n) { return isset(KitePanel_Connector::$args[$n]) ? (string) KitePanel_Connector::$args[$n] : ''; }
        function kp_text($m) { return html_entity_decode(strip_tags((string) $m), ENT_QUOTES, 'UTF-8'); }
        function kp_fail($m) { KitePanel_Connector::finish(null, trim(kp_text($m))); }
        function kp_done($x = null) {
            if (is_array($x)) $x += array('version' => $GLOBALS['wp_version'], 'php' => PHP_VERSION, 'connector' => KitePanel_Connector::VERSION);
            KitePanel_Connector::finish($x);
        }
        function kp_part_info() {
%INFO%
        }
        function kp_part_op() {
%OP%
        }
        function kp_part_database() {
%DATABASE%
        }
    }
}
register_uninstall_hook(__FILE__, array('KitePanel_Connector', 'uninstall'));
KitePanel_Connector::boot();
