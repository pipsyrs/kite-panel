package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/store"
)

// The tools Claude gets. Most are one route each: {x} in the path comes from the argument x, the
// other arguments go to the query string (GET, DELETE) or the JSON body.

type mcpArg struct {
	name, typ, desc string // typ: string | integer | boolean | strings | map | object
	required        bool
	enum            []string
	props           []mcpArg // object
}

type mcpTool struct {
	name, title, desc string
	level             int
	perm              auth.Perm // "" = every role
	route             string    // "GET /api/sites"
	args              []mcpArg
	fixed             map[string]any // sent along, not open to Claude
	run               func(c *mcpCaller, in map[string]any) (string, error)
	shape             func(any) any // trims the answer
}

func need(name, typ, desc string, enum ...string) mcpArg {
	return mcpArg{name: name, typ: typ, desc: desc, required: true, enum: enum}
}

func opt(name, typ, desc string, enum ...string) mcpArg {
	return mcpArg{name: name, typ: typ, desc: desc, enum: enum}
}

var (
	siteID    = need("id", "string", "Website id from website_list")
	fileSite  = need("site", "string", "Website id from website_list")
	logLimit  = opt("limit", "integer", "Lines to return, newest first (default 100)")
	logBefore = opt("before", "integer", "Continue: the value of the previous answer")
	logQ      = opt("q", "string", "Only lines with this text")
)

// siteArgs are the settings website_create and website_update share.
var siteArgs = []mcpArg{
	opt("aliases", "strings", "Other domains of the website, e.g. www.example.com"),
	opt("php_version", "string", "Installed PHP version for type php, e.g. 8.4"),
	opt("preset", "string", "PHP rewrite rules", "default", "wordpress", "laravel"),
	opt("proxy_url", "string", "Address for type proxy, e.g. http://127.0.0.1:3000"),
	opt("runtime_version", "string", "Installed Node.js, Python or Go version"),
	opt("app_port", "integer", "Port the app listens on (node, python, go)"),
	opt("app_command", "string", "Command that starts the app"),
	opt("app_build", "string", "Command that builds the app, e.g. npm ci"),
	opt("env", "map", "Environment variables of the app; on update they are added to the existing ones"),
	opt("doc_root", "string", "Folder served to visitors, relative to the website folder"),
	opt("web_server", "string", "Web server behind Nginx", "nginx", "apache", "caddy"),
	opt("upload_mb", "integer", "Largest upload in MB"),
	opt("note", "string", "Note shown in the panel"),
}

var mcpToolList = []*mcpTool{
	// Read
	{name: "server_status", title: "Server status", desc: "CPU, memory, disk, load, OS and installed software of the server.", route: "GET /api/server"},
	{name: "website_list", title: "List websites", desc: "All websites with id, domain, type, SSL and status.", route: "GET /api/sites", shape: hideEnv},
	{name: "website_get", title: "Website details", desc: "Settings of one website. Values of environment variables are hidden.", route: "GET /api/sites/{id}", args: []mcpArg{siteID}, shape: hideEnv},
	{name: "website_stats", title: "Website traffic", desc: "Requests, visitors, status codes and top pages of a website.", route: "GET /api/sites/{id}/stats",
		args: []mcpArg{siteID, opt("hours", "integer", "How far back (default 24)")}},
	{name: "website_disk_usage", title: "Website disk usage", desc: "Disk space used by each website.", route: "GET /api/sites/disk"},
	{name: "website_git_get", title: "Git deploy settings", desc: "Repository, branch and deploy command of a website.", route: "GET /api/sites/{id}/git", args: []mcpArg{siteID}},
	{name: "website_log", title: "Website log", desc: "Access, error, app or WAF log of a website.", route: "GET /api/logs/sites/{domain}/{log}",
		args: []mcpArg{need("domain", "string", "Main domain of the website"), need("log", "string", "Which log", "access", "error", "app", "waf"),
			logQ, opt("ip", "string", "Only this visitor"), opt("status", "string", "e.g. 404 or 5xx"), opt("method", "string", "e.g. POST"), logLimit, logBefore}},
	{name: "panel_log", title: "Panel activity", desc: "Who did what in the panel.", perm: auth.PermAuditView, route: "GET /api/logs/panel",
		args: []mcpArg{logQ, opt("user", "string", "Only this user"), opt("action", "string", "Actions that start with this, e.g. site."), opt("page", "integer", "Page"), opt("limit", "integer", "Entries per page")}},
	{name: "ssh_log", title: "SSH logins", desc: "Successful and failed SSH logins.", perm: auth.PermLogsServer, route: "GET /api/logs/ssh",
		args: []mcpArg{opt("status", "string", "Only these", "success", "failed"), opt("ip", "string", "Only this address"), logLimit, logBefore}},
	{name: "system_log_sources", title: "System log sources", desc: "Sources for system_log.", perm: auth.PermLogsServer, route: "GET /api/logs/system"},
	{name: "system_log", title: "System log", desc: "Journal, syslog, kernel, package and firewall logs.", perm: auth.PermLogsServer, route: "GET /api/logs/system/{source}",
		args: []mcpArg{need("source", "string", "Source from system_log_sources"), logQ, opt("level", "string", "Only this level"), logLimit, logBefore}},
	{name: "software_log_sources", title: "Software log sources", desc: "Logs of an installed app, for software_log.", perm: auth.PermLogsServer, route: "GET /api/logs/software/{app}/{version}",
		args: []mcpArg{need("app", "string", "App id, e.g. nginx"), need("version", "string", "Installed version from server_status")}},
	{name: "software_log", title: "Software log", desc: "Log of Nginx, PHP, a database or other software.", perm: auth.PermLogsServer, route: "GET /api/logs/software/{app}/{version}/{source}",
		args: []mcpArg{need("app", "string", "App id, e.g. nginx"), need("version", "string", "Installed version from server_status"), need("source", "string", "Source from software_log_sources"),
			logQ, opt("level", "string", "Only this level"), logLimit, logBefore}},
	{name: "database_list", title: "List databases", desc: "Databases, their users and the installed engines. Passwords are not included.", route: "GET /api/databases"},
	{name: "cron_list", title: "List cron jobs", desc: "Cron jobs of the websites and the server.", route: "GET /api/crons"},
	{name: "software_list", title: "Software catalogue", desc: "Software the panel can install, with its versions. Installed software is in server_status.", route: "GET /api/apps", shape: shortApps},
	{name: "job_list", title: "List jobs", desc: "The 50 latest jobs (installs, website changes, backups).", route: "GET /api/jobs",
		args: []mcpArg{opt("open", "boolean", "Only waiting and running jobs"), opt("site_id", "string", "Only jobs of this website")}},
	{name: "job_get", title: "Job result", desc: "Status and output of a job. With wait_seconds it answers as soon as the job has ended.",
		args: []mcpArg{need("id", "string", "Job id"), opt("wait_seconds", "integer", "Wait up to this long, at most 45")}, run: jobGet},
	{name: "alert_list", title: "Alerts", desc: "Monitoring alerts.", route: "GET /api/alerts",
		args: []mcpArg{opt("status", "string", "Only these", "firing", "resolved", "event"), opt("page", "integer", "Page")}},
	{name: "uptime_list", title: "Uptime checks", desc: "Uptime checks and their last results.", route: "GET /api/uptime"},
	{name: "process_list", title: "Processes", desc: "Running processes by CPU and memory.", perm: auth.PermLogsServer, route: "GET /api/system/processes"},
	{name: "backup_list", title: "List backups", desc: "Backups and backup schedules.", perm: auth.PermBackups, route: "GET /api/backups"},
	{name: "security_status", title: "Security status", desc: "Firewall, SSH and Fail2ban state.", perm: auth.PermSecurity, route: "GET /api/security"},
	{name: "security_risks", title: "Security risks", desc: "Security score and open risks of the server.", perm: auth.PermSecurity, route: "GET /api/security/risks"},
	{name: "waf_stats", title: "WAF statistics", desc: "Blocked requests by rule, country, address and website.", perm: auth.PermWAF, route: "GET /api/waf/stats",
		args: []mcpArg{opt("hours", "integer", "How far back (default 24)")}},
	{name: "waf_events", title: "WAF events", desc: "Blocked requests, newest first.", perm: auth.PermWAF, route: "GET /api/waf/events",
		args: []mcpArg{opt("page", "integer", "Page"), opt("per_page", "integer", "Entries per page, at most 100")}},
	{name: "docker_containers", title: "Docker containers", desc: "Containers and their state.", perm: auth.PermDocker, route: "GET /api/docker/containers"},
	{name: "docker_container_log", title: "Docker container log", desc: "Last lines a container wrote.", perm: auth.PermDocker, route: "GET /api/docker/containers/{id}/logs",
		args: []mcpArg{need("id", "string", "Container id"), opt("tail", "integer", "Lines")}},
	{name: "file_list", title: "List files", desc: "Files in a folder of a website.", perm: auth.PermFiles, route: "GET /api/files",
		args: []mcpArg{fileSite, need("path", "string", "Folder inside the website, / is its top")}},
	{name: "file_read", title: "Read file", desc: "Contents of a text file of a website.", perm: auth.PermFiles, route: "GET /api/files/read",
		args: []mcpArg{fileSite, need("path", "string", "File inside the website")}},

	// Manage
	{name: "website_create", title: "Create website", desc: "Creates a website. The domain must point to this server before SSL is issued. With install it also sets up WordPress or Laravel with a database, and the answer holds the new passwords: give them to the user.",
		level: mcpManage, perm: auth.PermSitesCreate, route: "POST /api/sites", shape: hideEnv,
		args: slices.Concat([]mcpArg{need("domain", "string", "Main domain"), need("type", "string", "Kind of website", "php", "static", "proxy", "node", "python", "go")}, siteArgs,
			[]mcpArg{opt("starter_page", "boolean", "Add an example page"), {name: "install", typ: "object", desc: "Install an application (type php)", props: []mcpArg{
				need("app", "string", "Application", "wordpress", "laravel"), need("engine", "string", "Database engine", "mysql", "postgresql"),
				need("db_name", "string", "Name of the new database and its user"), opt("ssl", "boolean", "Also request a certificate"), opt("title", "string", "Website title"),
				opt("admin_user", "string", "WordPress admin name"), opt("admin_email", "string", "WordPress admin email")}}})},
	{name: "website_update", title: "Change website", desc: "Changes settings of a website; what you leave out stays as it is.",
		level: mcpManage, perm: auth.PermSitesManage, run: websiteUpdate,
		args: slices.Concat([]mcpArg{siteID, opt("enabled", "boolean", "Website online"), opt("force_https", "boolean", "Redirect to HTTPS")}, siteArgs)},
	{name: "website_ssl_issue", title: "Issue SSL certificate", desc: "Requests a free Let's Encrypt certificate and turns on HTTPS.", level: mcpManage, perm: auth.PermSitesManage, route: "POST /api/sites/{id}/ssl",
		args: []mcpArg{siteID, opt("email", "string", "Address for expiry notices")}, fixed: map[string]any{"method": "http"}},
	{name: "website_app_control", title: "Start or stop app", desc: "Starts, stops or restarts the app (or Apache/Caddy) of a website.", level: mcpManage, perm: auth.PermSitesManage, route: "POST /api/sites/{id}/app",
		args: []mcpArg{siteID, need("op", "string", "What to do", "start", "stop", "restart")}},
	{name: "website_build", title: "Build app", desc: "Runs the build command of a Node.js, Python or Go website.", level: mcpManage, perm: auth.PermSitesManage, route: "POST /api/sites/{id}/build", args: []mcpArg{siteID}},
	{name: "website_git_deploy", title: "Deploy from Git", desc: "Pulls the configured repository and runs the deploy command.", level: mcpManage, perm: auth.PermSitesManage, route: "POST /api/sites/{id}/git/deploy", args: []mcpArg{siteID}},
	{name: "database_create", title: "Create database", desc: "Creates a database with its own user and a strong password. The answer holds the password.", level: mcpManage, perm: auth.PermSitesManage, route: "POST /api/databases",
		args: []mcpArg{need("engine", "string", "Engine", "mysql", "postgresql"), need("name", "string", "Database name"), need("username", "string", "User name"),
			opt("site_id", "string", "Website it belongs to"), opt("note", "string", "Note")}},
	{name: "cron_create", title: "Create cron job", desc: "Runs a command on a schedule as the website's user.", level: mcpManage, perm: auth.PermSitesManage, route: "POST /api/crons",
		args: []mcpArg{need("name", "string", "Name"), need("site_id", "string", "Website id"), need("schedule", "string", "Five cron fields, e.g. */5 * * * *"), need("command", "string", "Command")}, fixed: map[string]any{"enabled": true}},
	{name: "cron_update", title: "Change cron job", desc: "Changes a website's cron job; what you leave out stays as it is.", level: mcpManage, perm: auth.PermSitesManage, run: cronUpdate,
		args: []mcpArg{need("id", "string", "Cron job id"), opt("name", "string", "Name"), opt("schedule", "string", "Five cron fields"), opt("command", "string", "Command"), opt("enabled", "boolean", "Turned on")}},
	{name: "cron_run", title: "Run cron job now", desc: "Runs a website's cron job once, now.", level: mcpManage, perm: auth.PermSitesManage, run: cronDo("POST /api/crons/{id}/run"), args: []mcpArg{need("id", "string", "Cron job id")}},
	{name: "software_install", title: "Install software", desc: "Installs an app from the panel's catalogue.", level: mcpManage, perm: auth.PermAppsManage, route: "POST /api/apps/action",
		args: []mcpArg{need("app", "string", "App id from software_list"), need("version", "string", "Version from software_list"), opt("options", "strings", "Option ids, e.g. PHP extensions")}, fixed: map[string]any{"action": "install"}},
	{name: "software_update", title: "Update software", desc: "Updates an installed app within its version.", level: mcpManage, perm: auth.PermAppsManage, route: "POST /api/apps/action",
		args: []mcpArg{need("app", "string", "App id"), need("version", "string", "Installed version")}, fixed: map[string]any{"action": "update"}},
	{name: "software_service", title: "Start or stop software", desc: "Starts, stops, restarts or reloads the service of an installed app.", level: mcpManage, perm: auth.PermAppsManage, route: "POST /api/apps/service",
		args: []mcpArg{need("app", "string", "App id"), need("version", "string", "Installed version"), need("op", "string", "What to do", "start", "stop", "restart", "reload")}},
	{name: "backup_create", title: "Create backup", desc: "Backs up a website, a database or the whole server.", level: mcpManage, perm: auth.PermBackups, route: "POST /api/backups",
		args: []mcpArg{need("kind", "string", "What to back up", "site", "database", "full"), opt("target_id", "string", "Website or database id (not for full)")}},
	{name: "file_write", title: "Write file", desc: "Writes a text file of a website and replaces what was in it.", level: mcpManage, perm: auth.PermFiles, route: "PUT /api/files/write",
		args: []mcpArg{fileSite, need("path", "string", "File inside the website"), need("content", "string", "The whole new content"), opt("create_new", "boolean", "Fail if the file exists")}},
	{name: "file_mkdir", title: "Create folder", desc: "Creates a folder in a website.", level: mcpManage, perm: auth.PermFiles, route: "POST /api/files/mkdir", args: []mcpArg{fileSite, need("path", "string", "New folder")}},
	{name: "file_rename", title: "Move or rename file", desc: "Moves or renames a file or folder within a website.", level: mcpManage, perm: auth.PermFiles, route: "POST /api/files/rename",
		args: []mcpArg{fileSite, need("path", "string", "Current path"), need("to", "string", "New path")}},
	{name: "waf_block_ip", title: "Block IP address", desc: "Blocks an IP address or CIDR range on every website.", level: mcpManage, perm: auth.PermWAF, route: "POST /api/waf/block", args: []mcpArg{need("ip", "string", "IP address or CIDR")}},
	{name: "waf_unban_ip", title: "Lift WAF ban", desc: "Ends an automatic WAF ban of an IP address.", level: mcpManage, perm: auth.PermWAF, route: "POST /api/waf/unban", args: []mcpArg{need("ip", "string", "IP address")}},
	{name: "uptime_create", title: "Create uptime check", desc: "Checks a page of a website regularly and alerts when it is down.", level: mcpManage, perm: auth.PermSitesManage, route: "POST /api/uptime",
		args: []mcpArg{need("site_id", "string", "Website id"), opt("path", "string", "Page, / by default"), opt("https", "boolean", "Use HTTPS"), opt("keyword", "string", "Text the page must contain"),
			opt("expect_status", "integer", "Expected status code"), need("interval_sec", "integer", "Seconds between checks: 60, 300, 600, 1800 or 3600")}, fixed: map[string]any{"enabled": true}},
	{name: "alert_resolve", title: "Resolve alert", desc: "Marks an alert as resolved.", level: mcpManage, perm: auth.PermAuditView, route: "POST /api/alerts/{id}/resolve", args: []mcpArg{need("id", "string", "Alert id")}},
	{name: "repair_run", title: "Repair server", desc: "Checks the panel, website configs and crashed services and repairs them.", level: mcpManage, perm: auth.PermRepair, route: "POST /api/repair"},

	// Delete
	{name: "website_delete", title: "Delete website", desc: "Deletes a website. Files and databases stay unless chosen. Cannot be undone.", level: mcpFull, perm: auth.PermSitesCreate, route: "DELETE /api/sites/{id}",
		args: []mcpArg{siteID, opt("delete_files", "boolean", "Also delete its files"), opt("delete_databases", "boolean", "Also delete its databases")}},
	{name: "database_delete", title: "Delete database", desc: "Deletes a database and its user. Cannot be undone.", level: mcpFull, perm: auth.PermSitesManage, route: "DELETE /api/databases/{id}", args: []mcpArg{need("id", "string", "Database id")}},
	{name: "cron_delete", title: "Delete cron job", desc: "Deletes a website's cron job.", level: mcpFull, perm: auth.PermSitesManage, run: cronDo("DELETE /api/crons/{id}"), args: []mcpArg{need("id", "string", "Cron job id")}},
	{name: "file_delete", title: "Delete files", desc: "Deletes files or folders of a website. Cannot be undone.", level: mcpFull, perm: auth.PermFiles, route: "POST /api/files/delete",
		args: []mcpArg{fileSite, need("paths", "strings", "Files and folders inside the website")}},
	{name: "uptime_delete", title: "Delete uptime check", desc: "Deletes an uptime check.", level: mcpFull, perm: auth.PermSitesManage, route: "DELETE /api/uptime/{id}", args: []mcpArg{need("id", "string", "Uptime check id")}},
	{name: "software_remove", title: "Remove software", desc: "Removes an installed app; its settings and data stay.", level: mcpFull, perm: auth.PermAppsManage, route: "POST /api/apps/action",
		args: []mcpArg{need("app", "string", "App id"), need("version", "string", "Installed version")}, fixed: map[string]any{"action": "remove"}},
}

// allowed reports whether the connection's level and its owner's role include a tool.
func (t *mcpTool) allowed(ctx context.Context) bool {
	return t.level <= mcpLevel(mcpKeyFrom(ctx)) && (t.perm == "" || auth.Can(userFrom(ctx).Role, t.perm))
}

func (s *Server) mcpTools(ctx context.Context) []map[string]any {
	out := []map[string]any{}
	for _, t := range mcpToolList {
		if t.allowed(ctx) {
			out = append(out, map[string]any{"name": t.name, "title": t.title, "description": t.desc, "inputSchema": mcpSchema(t.args),
				"annotations": map[string]any{"title": t.title, "readOnlyHint": t.level == mcpRead, "destructiveHint": t.destructive(), "openWorldHint": false}})
		}
	}
	return out
}

// destructive marks tools that delete or overwrite something.
func (t *mcpTool) destructive() bool { return t.level == mcpFull || t.name == "file_write" }

func (s *Server) mcpTool(ctx context.Context, name string) *mcpTool {
	i := slices.IndexFunc(mcpToolList, func(t *mcpTool) bool { return t.name == name })
	if i < 0 || !mcpToolList[i].allowed(ctx) {
		return nil
	}
	return mcpToolList[i]
}

func mcpSchema(args []mcpArg) map[string]any {
	props, required := map[string]any{}, []string{}
	for _, a := range args {
		var p map[string]any
		switch a.typ {
		case "strings":
			p = map[string]any{"type": "array", "items": map[string]string{"type": "string"}}
		case "map":
			p = map[string]any{"type": "object", "additionalProperties": map[string]string{"type": "string"}}
		case "object":
			p = mcpSchema(a.props)
		default:
			p = map[string]any{"type": a.typ}
		}
		p["description"] = a.desc
		if len(a.enum) > 0 {
			p["enum"] = a.enum
		}
		props[a.name] = p
		if a.required {
			required = append(required, a.name)
		}
	}
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

// checkArgs compares arguments with their schema; messages are for Claude, which then corrects itself.
func checkArgs(args []mcpArg, in map[string]any) error {
	for name := range in {
		if !slices.ContainsFunc(args, func(a mcpArg) bool { return a.name == name }) {
			return fmt.Errorf("unknown argument %q", truncate(name, 50))
		}
	}
	for _, a := range args {
		v, ok := in[a.name]
		if !ok || v == nil {
			if a.required {
				return fmt.Errorf("argument %q is required", a.name)
			}
			delete(in, a.name)
			continue
		}
		str, isStr := v.(string)
		switch a.typ {
		case "string":
			ok = isStr && (!a.required || str != "" || a.name == "content")
		case "integer":
			n, isNum := v.(json.Number)
			_, err := n.Int64()
			ok = isNum && err == nil
		case "boolean":
			_, ok = v.(bool)
		case "strings":
			l, isList := v.([]any)
			ok = isList && (!a.required || len(l) > 0) && !slices.ContainsFunc(l, func(x any) bool { _, s := x.(string); return !s })
		case "map":
			var m map[string]any
			if m, ok = v.(map[string]any); ok {
				for _, x := range m {
					if _, s := x.(string); !s {
						ok = false
					}
				}
			}
		case "object":
			var m map[string]any
			if m, ok = v.(map[string]any); ok {
				if err := checkArgs(a.props, m); err != nil {
					return fmt.Errorf("%s: %w", a.name, err)
				}
			}
		}
		if !ok {
			return fmt.Errorf("argument %q has the wrong type or is empty", a.name)
		}
		if len(a.enum) > 0 && !slices.Contains(a.enum, str) {
			return fmt.Errorf("argument %q must be one of: %s", a.name, strings.Join(a.enum, ", "))
		}
	}
	return nil
}

func (t *mcpTool) call(c *mcpCaller, in map[string]any) (string, error) {
	if in == nil {
		in = map[string]any{}
	}
	if err := checkArgs(t.args, in); err != nil {
		return "", err
	}
	if t.run != nil {
		return t.run(c, in)
	}
	for k, v := range t.fixed {
		in[k] = v
	}
	raw, err := c.do(t.route, in)
	if err != nil || t.shape == nil {
		return string(raw), err
	}
	return reshape(raw, t.shape)
}

func reshape(raw []byte, f func(any) any) (string, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return "", errors.New("the panel sent an unreadable answer")
	}
	b, err := json.Marshal(f(v))
	return string(b), err
}

// mcpCaller sends requests to the panel's own routes on behalf of a tool call.
type mcpCaller struct {
	r      *http.Request // carries the user and the connection in its context
	routes http.Handler
}

// do calls "METHOD /path/{arg}" and returns the body, or the error message of the panel.
func (c *mcpCaller) do(route string, in map[string]any) ([]byte, error) {
	method, path, _ := strings.Cut(route, " ")
	rest := map[string]any{}
	for k, v := range in {
		if strings.Contains(path, "{"+k+"}") {
			path = strings.ReplaceAll(path, "{"+k+"}", url.PathEscape(fmt.Sprint(v)))
		} else {
			rest[k] = v
		}
	}
	var body []byte
	if method == http.MethodGet || method == http.MethodDelete {
		q := url.Values{}
		for k, v := range rest {
			if b, ok := v.(bool); !ok {
				q.Set(k, fmt.Sprint(v))
			} else if b {
				q.Set(k, "1")
			}
		}
		path += "?" + q.Encode()
	} else {
		body, _ = json.Marshal(rest)
	}
	req, err := http.NewRequestWithContext(c.r.Context(), method, path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid argument")
	}
	req.Host, req.RemoteAddr, req.TLS = c.r.Host, c.r.RemoteAddr, c.r.TLS
	req.Header["X-Forwarded-For"] = c.r.Header.Values("X-Forwarded-For")
	req.Header.Set("Content-Type", "application/json")
	w := &mcpRecorder{header: http.Header{}, code: 200}
	c.routes.ServeHTTP(w, req)
	if w.code < 200 || w.code > 299 {
		var e apiError
		if json.Unmarshal(w.body.Bytes(), &e) != nil || e.Error == "" {
			e.Error = "the panel refused the request"
		}
		return nil, errors.New(e.Error)
	}
	return w.body.Bytes(), nil
}

// mcpRecorder keeps an answer in memory.
type mcpRecorder struct {
	header http.Header
	code   int
	wrote  bool
	body   bytes.Buffer
}

func (w *mcpRecorder) Header() http.Header { return w.header }

func (w *mcpRecorder) WriteHeader(code int) {
	if !w.wrote {
		w.code, w.wrote = code, true
	}
}

func (w *mcpRecorder) Write(b []byte) (int, error) {
	w.wrote = true
	return w.body.Write(b)
}

// clipText cuts a long result and says so.
func clipText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit], "") + "\n[cut: the answer was longer; ask for less, e.g. with limit, q or page]"
}

// --- tools with more than one step ---

// siteFields are the settings PUT /api/sites/{id} expects back.
var siteFields = []string{"aliases", "type", "preset", "php_version", "proxy_url", "runtime_version", "app_port", "app_command", "app_build",
	"env", "ssl", "force_https", "enabled", "upload_mb", "note", "doc_root", "web_server"}

func (c *mcpCaller) object(route string, in map[string]any) (map[string]any, error) {
	raw, err := c.do(route, in)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&out) != nil {
		return nil, errors.New("the panel sent an unreadable answer")
	}
	return out, nil
}

func websiteUpdate(c *mcpCaller, in map[string]any) (string, error) {
	id := map[string]any{"id": in["id"]}
	cur, err := c.object("GET /api/sites/{id}", id)
	if err != nil {
		return "", err
	}
	body := id
	for _, k := range siteFields {
		body[k] = cur[k]
	}
	for k, v := range in {
		if env, ok := body["env"].(map[string]any); ok && k == "env" {
			for name, val := range v.(map[string]any) {
				env[name] = val
			}
			continue
		}
		body[k] = v
	}
	raw, err := c.do("PUT /api/sites/{id}", body)
	if err != nil {
		return "", err
	}
	return reshape(raw, hideEnv)
}

// siteCron finds a website's cron job. Those of the server run as root and are not for Claude.
func (c *mcpCaller) siteCron(id any) (*store.Cron, error) {
	raw, err := c.do("GET /api/crons", nil)
	if err != nil {
		return nil, err
	}
	var list []store.Cron
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, errors.New("the panel sent an unreadable answer")
	}
	i := slices.IndexFunc(list, func(x store.Cron) bool { return x.ID == id })
	if i < 0 {
		return nil, errors.New("cron job not found")
	}
	if list[i].SiteID == nil {
		return nil, errors.New("server cron jobs can only be managed in the panel")
	}
	return &list[i], nil
}

func cronDo(route string) func(*mcpCaller, map[string]any) (string, error) {
	return func(c *mcpCaller, in map[string]any) (string, error) {
		if _, err := c.siteCron(in["id"]); err != nil {
			return "", err
		}
		raw, err := c.do(route, in)
		return string(raw), err
	}
}

func cronUpdate(c *mcpCaller, in map[string]any) (string, error) {
	x, err := c.siteCron(in["id"])
	if err != nil {
		return "", err
	}
	body := map[string]any{"name": x.Name, "site_id": *x.SiteID, "schedule": x.Schedule, "command": x.Command, "enabled": x.Enabled}
	for k, v := range in {
		body[k] = v
	}
	raw, err := c.do("PUT /api/crons/{id}", body)
	return string(raw), err
}

const (
	jobWaitMax   = 45 // seconds; below the usual proxy timeout of 60
	jobOutputMax = 12_000
)

func jobGet(c *mcpCaller, in map[string]any) (string, error) {
	wait := int64(0)
	if n, ok := in["wait_seconds"].(json.Number); ok {
		wait, _ = n.Int64()
	}
	until := time.Now().Add(time.Duration(min(max(wait, 0), jobWaitMax)) * time.Second)
	for {
		j, err := c.object("GET /api/jobs/{id}", map[string]any{"id": in["id"]})
		if err != nil {
			return "", err
		}
		status, _ := j["status"].(string)
		if !store.JobOpen(status) || !time.Now().Before(until) {
			if out, _ := j["output"].(string); len(out) > jobOutputMax { // the end tells what went wrong
				j["output"] = "[start cut]\n" + strings.ToValidUTF8(out[len(out)-jobOutputMax:], "")
			}
			b, err := json.Marshal(j)
			return string(b), err
		}
		select {
		case <-c.r.Context().Done():
			return "", errors.New("cancelled")
		case <-time.After(time.Second):
		}
	}
}

// hideEnv blanks the values of environment variables: they are often passwords.
func hideEnv(v any) any {
	switch x := v.(type) {
	case []any:
		for i := range x {
			x[i] = hideEnv(x[i])
		}
	case map[string]any:
		if env, ok := x["env"].(map[string]any); ok {
			for k := range env {
				env[k] = "(hidden)"
			}
		}
		if site, ok := x["site"]; ok {
			x["site"] = hideEnv(site)
		}
	}
	return v
}

// shortApps keeps what Claude needs to choose and install an app.
func shortApps(v any) any {
	root, _ := v.(map[string]any)
	apps, _ := root["apps"].([]any)
	out := []any{}
	for _, a := range apps {
		x, ok := a.(map[string]any)
		if !ok {
			continue
		}
		short := map[string]any{}
		for _, k := range []string{"id", "name", "category", "description", "versions", "requires", "conflicts"} {
			if x[k] != nil {
				short[k] = x[k]
			}
		}
		opts := []any{}
		list, _ := x["options"].([]any)
		for _, o := range list {
			if m, ok := o.(map[string]any); ok {
				opts = append(opts, m["id"])
			}
		}
		if len(opts) > 0 {
			short["options"] = opts
		}
		out = append(out, short)
	}
	return out
}
