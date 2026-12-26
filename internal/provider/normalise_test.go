package provider

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// What the real API does to the values it is sent (packages/monitoring: config.ts, flow.ts, heartbeat.ts,
// assertions.ts, server-logs.ts, target.ts), for the parts the tests use.

// pageAddress is checkUrl: the address as the URL parser writes it.
func pageAddress(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return v
	}
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}

func trimmed(v any) any {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return v
}

// complete is a zod object: defaults for the keys left out, and `trim` keys trimmed.
func complete(v any, defaults map[string]any, trim ...string) map[string]any {
	out := map[string]any{}
	for k, d := range defaults {
		out[k] = d
	}
	in, _ := v.(map[string]any)
	for k, x := range in {
		out[k] = x
	}
	for _, k := range trim {
		if x, ok := out[k]; ok {
			out[k] = trimmed(x)
		}
	}
	return out
}

func each(v any, f func(any) any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	out := make([]any, len(list))
	for i, x := range list {
		out[i] = f(x)
	}
	return out
}

func completeAssertion(v any) any {
	return complete(v, map[string]any{"value": ""}, "path")
}

// maskSecret is a flow's password or token as the API returns it.
func maskSecret(v any) any {
	e := complete(v, map[string]any{"value": "", "secret": false}, "name")
	if e["secret"] == true {
		e["value"], e["saved"] = "", true
	}
	return e
}

var stepDefaults = map[string]map[string]any{
	"open":    {"url": ""},
	"submit":  {"form": "", "fields": []any{}},
	"follow":  {},
	"click":   {},
	"request": {"method": "GET", "headers": []any{}, "body": ""},
}

// normaliseMonitor turns a merged monitor body into what the API stores and returns.
func (f *fakeAPI) normaliseMonitor(m map[string]any) {
	m["name"] = trimmed(m["name"])
	kind, config := m["type"].(string), m["config"].(map[string]any)
	switch kind {
	case "http", "crawl", "flow":
		m["target"] = pageAddress(m["target"])
	}
	for k, v := range config {
		switch k {
		case "expectedStatus":
			config[k] = trimmed(v)
		case "headers":
			config[k] = each(v, func(h any) any {
				e := complete(h, nil, "name")
				if e["name"] == "Authorization" {
					e["value"], e["saved"] = "", true
				}
				return e
			})
		case "assertions":
			config[k] = each(v, completeAssertion)
		case "logs":
			config[k] = each(v, func(r any) any {
				return complete(r, map[string]any{"regex": false, "minCount": 1.0, "windowMinutes": 5.0}, "label", "path")
			})
		case "performancePages":
			config[k] = each(v, pageAddress)
		case "steps":
			config[k] = each(v, func(s any) any {
				step := complete(s, map[string]any{"expectedStatus": "200-399", "text": nil, "assertions": []any{}, "save": []any{}}, "expectedStatus", "url", "form", "link")
				step = complete(step, nil)
				for key, d := range stepDefaults[step["action"].(string)] {
					if _, ok := step[key]; !ok {
						step[key] = d
					}
				}
				if _, ok := step["id"]; !ok {
					f.next++
					step["id"] = fmt.Sprintf("step_%d", f.next)
				}
				step["assertions"] = each(step["assertions"], completeAssertion)
				for _, key := range []string{"fields", "headers"} {
					if list, ok := step[key]; ok {
						step[key] = each(list, maskSecret)
					}
				}
				return step
			})
		case "schedule":
			if v == nil {
				continue
			}
			s := complete(v, map[string]any{"timeZone": "UTC"}, "cron", "timeZone")
			config[k] = s
			// monitorInterval: a cron job's interval follows from its schedule.
			m["intervalSeconds"] = 86400.0
			if strings.Fields(s["cron"].(string))[1] == "*" {
				m["intervalSeconds"] = 3600.0
			}
		}
	}
	if kind == "crawl" {
		m["intervalSeconds"] = 86400.0
	}
	if kind == "server" {
		m["intervalSeconds"] = 60.0
	}
}

func startFake(t *testing.T) *fakeAPI {
	api := &fakeAPI{monitors: map[string]map[string]any{}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	t.Setenv("UPTIMECHECK_ENDPOINT", srv.URL)
	t.Setenv("UPTIMECHECK_API_KEY", "uc_test")
	return api
}

// change edits the only monitor or thing of the fake API with this name (or title), like someone in the app.
func (f *fakeAPI) change(t *testing.T, name string, edit func(map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, all := range []map[string]map[string]any{f.monitors, f.things} {
		for _, m := range all {
			if m["name"] == name || m["title"] == name {
				edit(m)
				return
			}
		}
	}
	t.Fatalf("nothing is called %q", name)
}

var updatesInPlace = func(address string) tfresource.ConfigPlanChecks {
	return tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}
}

func site(target, name string) string {
	return fmt.Sprintf(`
resource "uptimecheck_monitor" "site" {
  type   = "http"
  name   = %q
  target = %q
}
`, name, target)
}

// The API returns https://example.com as https://example.com/.
func TestAccTargetWithoutPath(t *testing.T) {
	api := startFake(t)
	const address = "uptimecheck_monitor.site"
	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []tfresource.TestStep{
			// Each step also checks that the plan after it is empty.
			{Config: site("https://example.com", "Site"), Check: tfresource.TestCheckResourceAttr(address, "target", "https://example.com")},
			{Config: site("https://example.com", "Renamed\n"), ConfigPlanChecks: updatesInPlace(address), Check: tfresource.TestCheckResourceAttr(address, "target", "https://example.com")},
			{Config: site("https://EXAMPLE.com", "Renamed\n"), ConfigPlanChecks: updatesInPlace(address), Check: tfresource.TestCheckResourceAttr(address, "target", "https://EXAMPLE.com")},
			{
				// Another address set in the app is still drift.
				PreConfig: func() {
					api.change(t, "Renamed", func(m map[string]any) { m["target"] = "https://other.example.com/" })
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check:              tfresource.TestCheckResourceAttr(address, "target", "https://other.example.com/"),
			},
			{Config: site("https://example.com", "Renamed\n"), ConfigPlanChecks: updatesInPlace(address)},
			{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"target", "name"}},
		},
	})
}

const nestedConfig = `
resource "uptimecheck_monitor" "flow" {
  type             = "flow"
  name             = "Log in"
  target           = "https://shop.example.com"
  interval_seconds = 300
  config = jsonencode({
    steps = [
      { action = "open", url = "/login" },
      { action = "submit", fields = [{ name = "email", value = "test@example.com" }, { name = "password", value = %q, secret = true }], expectedStatus = "200 " },
      { action = "request", url = "/api/me", assertions = [{ source = "json", path = "$.id", op = "exists" }] },
    ]
  })
}

resource "uptimecheck_monitor" "job" {
  type   = "heartbeat"
  name   = "Nightly"
  config = jsonencode({ schedule = { cron = "0 3 * * *" } })
}

resource "uptimecheck_monitor" "api" {
  type   = "http"
  name   = "API"
  target = "https://api.example.com/health"
  config = jsonencode({ assertions = [{ source = "json", path = "$.status", op = "exists" }] })
}

resource "uptimecheck_monitor" "server" {
  type   = "server"
  name   = "web-1"
  config = jsonencode({ logs = [{ label = "Nginx", path = "/var/log/nginx/error.log", match = "error" }] })
}

resource "uptimecheck_monitor" "scan" {
  type   = "crawl"
  name   = "Scan"
  target = "https://example.com"
  config = jsonencode({ performancePages = ["https://shop.example.com", "https://example.com/pricing"] })
}
`

// Objects inside config come back with the API's defaults, ids and masked secrets.
func TestAccNestedConfig(t *testing.T) {
	api := startFake(t)
	drift := func(name string, edit func(config map[string]any)) tfresource.TestStep {
		return tfresource.TestStep{
			PreConfig:          func() { api.change(t, name, func(m map[string]any) { edit(m["config"].(map[string]any)) }) },
			Config:             fmt.Sprintf(nestedConfig, "second"),
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		}
	}
	first := func(v any) map[string]any { return v.([]any)[0].(map[string]any) }
	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []tfresource.TestStep{
			{Config: fmt.Sprintf(nestedConfig, "first"), Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr("uptimecheck_monitor.job", "config", `{"schedule":{"cron":"0 3 * * *"}}`),
				tfresource.TestCheckResourceAttr("uptimecheck_monitor.scan", "config", `{"performancePages":["https://shop.example.com","https://example.com/pricing"]}`),
			)},
			{Config: fmt.Sprintf(nestedConfig, "second"), ConfigPlanChecks: updatesInPlace("uptimecheck_monitor.flow")},
			// A default the user didn't write, changed in the app, isn't theirs to manage.
			{
				PreConfig: func() {
					api.change(t, "web-1", func(m map[string]any) { first(m["config"].(map[string]any)["logs"])["minCount"] = 5.0 })
				},
				Config:   fmt.Sprintf(nestedConfig, "second"),
				PlanOnly: true,
			},
			// Values they did write are, at any depth.
			drift("web-1", func(c map[string]any) { first(c["logs"])["match"] = "warning" }),
			{Config: fmt.Sprintf(nestedConfig, "second")},
			drift("Log in", func(c map[string]any) { c["steps"] = c["steps"].([]any)[:2] }),
			{Config: fmt.Sprintf(nestedConfig, "second")},
			drift("Scan", func(c map[string]any) {
				c["performancePages"] = append(c["performancePages"].([]any), "https://example.com/about")
			}),
		},
	})
}

// A cron job's interval follows from its schedule, so a new schedule means a new interval.
func TestAccScheduleChangesInterval(t *testing.T) {
	startFake(t)
	job := func(name, cron string) string {
		return fmt.Sprintf(`
resource "uptimecheck_monitor" "job" {
  type   = "heartbeat"
  name   = %q
  config = jsonencode({ schedule = { cron = %q, timeZone = "UTC" } })
}
`, name, cron)
	}
	const address = "uptimecheck_monitor.job"
	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []tfresource.TestStep{
			{Config: job("Job", "0 3 * * *"), Check: tfresource.TestCheckResourceAttr(address, "interval_seconds", "86400")},
			{Config: job("Job", "0 * * * *"), Check: tfresource.TestCheckResourceAttr(address, "interval_seconds", "3600")},
			{Config: job("Renamed", "0 * * * *"), Check: tfresource.TestCheckResourceAttr(address, "interval_seconds", "3600")},
		},
	})
}

// Texts written as heredocs end with a newline, which the API trims.
func TestAccStatusPageHeredocs(t *testing.T) {
	api := startFake(t)
	page := func(announcement string) string {
		return fmt.Sprintf(`
resource "uptimecheck_monitor" "site" {
  type   = "http"
  name   = "Site"
  target = "https://example.com/"
}

resource "uptimecheck_status_page" "acme" {
  title        = "Acme status"
  description  = <<-EOT
    Our website and API.
  EOT
  announcement = <<-EOT
    %s
  EOT
  components = [{
    monitor_id  = uptimecheck_monitor.site.id
    name        = "Website "
    description = <<-EOT
      Cart and payment
    EOT
  }]
}
`, announcement)
	}
	const address = "uptimecheck_status_page.acme"
	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []tfresource.TestStep{
			{Config: page("Maintenance on Sunday."), Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(address, "announcement", "Maintenance on Sunday.\n"),
				tfresource.TestCheckResourceAttr(address, "description", "Our website and API.\n"),
				tfresource.TestCheckResourceAttr(address, "components.0.description", "Cart and payment\n"),
				func(*terraform.State) error {
					var got any
					api.change(t, "Acme status", func(p map[string]any) { got = p["announcement"] })
					if got != "Maintenance on Sunday." {
						return fmt.Errorf("the fake API should trim like the real one, has %q", got)
					}
					return nil
				},
			)},
			{Config: page("Maintenance on Monday."), ConfigPlanChecks: updatesInPlace(address)},
			{
				PreConfig: func() {
					api.change(t, "Acme status", func(p map[string]any) {
						p["componentList"].([]any)[0].(map[string]any)["description"] = "Changed in the app"
					})
				},
				Config:             page("Maintenance on Monday."),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// forgetful is the provider as it was before 0.2.2: nothing in private state.
type forgetful struct{ tfprotov6.ProviderServer }

func (f forgetful) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	resp, err := f.ProviderServer.ApplyResourceChange(ctx, req)
	if resp != nil {
		resp.Private = nil
	}
	return resp, err
}

func (f forgetful) ReadResource(ctx context.Context, req *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	resp, err := f.ProviderServer.ReadResource(ctx, req)
	if resp != nil {
		resp.Private = nil
	}
	return resp, err
}

// State written by 0.2.1, which only could hold the API's own values, plans nothing after the upgrade.
func TestAccStateFromBeforeAnswersWereKept(t *testing.T) {
	startFake(t)
	old := map[string]func() (tfprotov6.ProviderServer, error){"uptimecheck": func() (tfprotov6.ProviderServer, error) {
		p, err := factories()["uptimecheck"]()
		return forgetful{p}, err
	}}
	config := func(description string) string {
		return fmt.Sprintf(`
resource "uptimecheck_monitor" "site" {
  type   = "http"
  name   = "Site"
  target = "https://example.com/"
  config = jsonencode({ expectedStatus = "200", headers = [{ name = "Authorization", value = "Bearer abc" }, { name = "Accept", value = "*/*" }] })
}

resource "uptimecheck_monitor" "job" {
  type   = "heartbeat"
  name   = "Job"
  config = jsonencode({ schedule = { cron = "0 3 * * *", timeZone = "UTC" } })
}

resource "uptimecheck_status_page" "acme" {
  title       = "Acme status"
  description = %q
  components  = [{ monitor_id = uptimecheck_monitor.site.id, name = "Website" }]
}
`, description)
	}
	tfresource.Test(t, tfresource.TestCase{
		Steps: []tfresource.TestStep{
			{ProtoV6ProviderFactories: old, Config: config("Our website.")},
			{ProtoV6ProviderFactories: factories(), Config: config("Our website."), PlanOnly: true},
			{ProtoV6ProviderFactories: factories(), Config: config("Our website.\n"), ConfigPlanChecks: updatesInPlace("uptimecheck_status_page.acme")},
		},
	})
}

// The API trims the names of projects and alert channels; the state keeps them as written.
func TestAccNamesOfProjectsAndChannels(t *testing.T) {
	api := startFake(t)
	named := func(name string) string {
		return fmt.Sprintf(`
resource "uptimecheck_project" "p" { name = "P%s" }
resource "uptimecheck_alert_channel" "c" {
  type   = "email"
  name   = "C%s"
  config = { to = "ops@example.com" }
}
`, name, name)
	}
	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: factories(),
		Steps: []tfresource.TestStep{
			{Config: named(`\n`), Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr("uptimecheck_project.p", "name", "P\n"),
				tfresource.TestCheckResourceAttr("uptimecheck_alert_channel.c", "name", "C\n"),
			)},
			{Config: named(" two "), Check: tfresource.TestCheckResourceAttr("uptimecheck_project.p", "name", "P two ")},
			// A name changed in the app is still drift.
			{
				PreConfig:          func() { api.change(t, "C two", func(c map[string]any) { c["name"] = "Changed" }) },
				Config:             named(" two "),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAsWritten(t *testing.T) {
	text := func(s string) *string { return &s }
	for _, c := range []struct {
		name      string
		mine      types.String
		now, last *string
		want      types.String
	}{
		{"the answer it gave", types.StringValue("a\n"), text("a"), text("a"), types.StringValue("a\n")},
		{"changed since", types.StringValue("a\n"), text("b"), text("a"), types.StringValue("b")},
		{"nothing remembered", types.StringValue("a"), text("b"), nil, types.StringValue("b")},
		{"cleared, nothing remembered", types.StringValue("a"), nil, nil, types.StringNull()},
		{"cleared", types.StringValue("a"), text(""), text("a"), types.StringNull()},
		{"blank is none", types.StringValue("\n"), nil, nil, types.StringValue("\n")},
		{"imported", types.StringNull(), text("a"), nil, types.StringValue("a")},
		{"set by the API", types.StringUnknown(), text("a"), text("a"), types.StringValue("a")},
	} {
		if got := asWritten(c.mine, c.now, c.last); !got.Equal(c.want) {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
