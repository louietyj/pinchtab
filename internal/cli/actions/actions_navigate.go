package actions

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pinchtab/pinchtab/internal/autosolver"
	"github.com/pinchtab/pinchtab/internal/cli"
	"github.com/pinchtab/pinchtab/internal/cli/apiclient"
	"github.com/pinchtab/pinchtab/internal/cli/output"
	"github.com/pinchtab/pinchtab/internal/httpx"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Back navigates the current (or specified) tab back in history.
func Back(client *http.Client, base, token string, cmd *cobra.Command) {
	historyNav(client, base, token, "back", cmd)
}

// Forward navigates the current (or specified) tab forward in history.
func Forward(client *http.Client, base, token string, cmd *cobra.Command) {
	historyNav(client, base, token, "forward", cmd)
}

// Reload reloads the current (or specified) tab.
func Reload(client *http.Client, base, token string, cmd *cobra.Command) {
	historyNav(client, base, token, "reload", cmd)
}

// historyNav is the one body behind back, forward and reload. The server answers
// all three from a single handler returning {"tabId","url"}, so the CLI reports
// the landed URL the same way for each rather than keeping three copies that
// drift — reload used to discard the response and print a bare OK.
func historyNav(client *http.Client, base, token, action string, cmd *cobra.Command) {
	tabID, _ := cmd.Flags().GetString("tab")
	path := "/" + action
	if tabID != "" {
		path = "/tabs/" + tabID + "/" + action
	}
	path = appendDismissBannersQuery(path, cmd)

	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		apiclient.DoPost(client, base, token, path, nil)
		return
	}

	result := apiclient.DoPostQuiet(client, base, token, path, nil)
	if landed := landedURL(result); landed != "" {
		output.Value(landed)
	} else {
		output.Success()
	}

	printPostActionOutput(client, base, token, tabID, cmd)
}

// printPostActionOutput runs the shared --snap / --snap-diff / --text tail. The
// snapshot is fetched for the resolved tabID, but the vocabulary token it returns
// is filed as the CURRENT tab's only when the user named no --tab, so a later
// implicit ref action (the common nav --snap then fill e0 flow) echoes it — the
// resolved id is always non-empty here and keying implicit on it would never set
// the current pointer.
func printPostActionOutput(client *http.Client, base, token, tabID string, cmd *cobra.Command) {
	snap, _ := cmd.Flags().GetBool("snap")
	snapDiff, _ := cmd.Flags().GetBool("snap-diff")
	text, _ := cmd.Flags().GetBool("text")
	if snap || snapDiff || text {
		settleDOM(client, base, token, tabID, stepSettleMs, false)
	}
	if snap || snapDiff {
		fetchAndPrintSnapshot(client, base, token, cmd, tabID, snapDiff)
	}
	if text {
		fetchAndPrintText(client, base, token, tabID)
	}
}

// landedURL is the URL the navigation actually ended on, which is not the
// requested one whenever a redirect, login wall or error page intervened. Empty
// when the response carries none, so callers can stay terse instead of printing
// a blank line.
func landedURL(result map[string]any) string {
	landed, _ := result["url"].(string)
	return landed
}

// autoSolveHint reports a challenge the server solved during this navigate. It
// goes to stderr, because stdout carries only the tab ID for
// `TAB=$(pinchtab nav URL)`.
//
// The "do not click" half is load-bearing: a solve injects a token and never
// ticks the widget, so the page still shows an unchecked "I'm not a robot" box
// and a snapshot still lists it. A caller told to submit the form reads that as
// work left to do, and clicking it discards a solve already paid for.
func autoSolveHint(result map[string]any) string {
	raw, ok := result["autoSolve"].(map[string]any)
	if !ok {
		return ""
	}
	// Solved between steps, by the tab's watcher: this step waited for it.
	if before, _ := raw["beforeStep"].(bool); before {
		rest := maps.Clone(raw)
		delete(rest, "beforeStep")
		if hint := autoSolveHint(map[string]any{"autoSolve": rest}); hint != "" {
			return "a captcha opened after your last step, and pinchtab dealt with it before running this one: " + hint
		}
		return ""
	}

	if none, _ := raw["noChallenge"].(bool); none {
		return ""
	}

	challenge, _ := raw["challengeType"].(string)
	if challenge == "" {
		challenge = "captcha"
	}

	if pending, _ := raw["pending"].(bool); pending {
		if retryIn, ok := raw["retryInSec"].(float64); ok && retryIn > 0 {
			return fmt.Sprintf(
				"a %s challenge on this page is still pinchtab's: it will try it again by itself in about %.0fs. "+
					"Don't touch the page, and don't navigate away (that cancels the retry). Run `sleep %.0f; %s` "+
					"to see the result. If the challenge is still there after that, pinchtab has given up and it is yours to try.",
				challenge, retryIn, retryIn+5, pendingSolveCheck(result))
		}
		return fmt.Sprintf(
			"a %s challenge on this page is still being solved in the background, and steps on this tab "+
				"stop waiting for it after two minutes. Do NOT click the captcha widget or navigate away. "+
				"`pinchtab wait --captcha` waits for the solve (up to 5 minutes; --timeout-ms for longer); "+
				"or do something else meanwhile.",
			challenge)
	}

	if left, _ := raw["leftToBrowser"].(bool); left {
		return "this page uses invisible reCAPTCHA v3, and pinchtab is NOT solving it: the browser's own " +
			"token is used, and usually passes. If submitting the form fails a security or robot check " +
			"(\"Security check didn't pass\"), reload the page, fill the form again, and run `pinchtab solve` " +
			"right before the click that submits: it buys a high-score token (~$0.003) for the page to send instead. " +
			"Sites refuse some bought tokens too, so if that fails, the same again may pass."
	}

	if solved, _ := raw["solved"].(bool); solved {
		// "cleared" means no solver succeeded and the challenge went away, which
		// a Cloudflare interstitial does on its own.
		solver, _ := raw["solver"].(string)
		if solver == "cleared" {
			return fmt.Sprintf("a %s challenge on this page cleared on its own; the page is ready to use.", challenge)
		}
		// Only the site knows if it takes a bought token: Fanatical refused about half of CapSolver's.
		if _, token := autosolver.KeyGatedSolverNamed(solver); token {
			return fmt.Sprintf(
				"%s bought a token for the %s challenge on this page and injected it; the site has not confirmed it, "+
					"and sites do reject bought tokens. Look at the page to see what it did with it. Do NOT click the "+
					"captcha widget: it stays unticked, and clicking it discards the token. `pinchtab solve` buys a new "+
					"token for a challenge that is showing.",
				solver, challenge)
		}
		by := "for you"
		if solver != "" {
			by = "by " + solver
		}
		return fmt.Sprintf(
			"a %s challenge on this page was already solved %s -- do NOT click the "+
				"captcha widget. It stays visually unticked even when solved; the page is ready to use.",
			challenge, by)
	}

	// Final: nothing more is scheduled, so the challenge is the caller's now,
	// unless nothing can pass it. Earlier types in "a, then b" were solved; only
	// the last one was not.
	lead := ""
	if i := strings.LastIndex(challenge, ", then "); i >= 0 {
		lead = fmt.Sprintf("pinchtab solved a %s challenge, then ", challenge[:i])
		challenge = challenge[i+len(", then "):]
	}
	next := "pinchtab has given up on it; it is yours to try."
	msg, _ := raw["error"].(string)
	if strings.Contains(msg, "blocked outright") {
		// No solver passes it, but a fresh browser has: after `server restart`
		// and a new nav, an AliExpress item page loaded again. Whether the
		// restart, the time, or a new egress IP did it is not known yet.
		next = "No solver gets past this block. Restart the browser once (`pinchtab server restart`), then nav to the page again; if it is still blocked, go on without it."
		if os.Getenv("PINCHTAB_SERVER") != "" {
			// `server restart` only reaches a server this machine's config runs.
			next = "No solver gets past this block; go on without the page."
		}
	}
	if msg != "" {
		return fmt.Sprintf("%sa %s challenge on this page was NOT solved: %s. %s `nav --json` lists each solver's attempt.", lead, challenge, msg, next)
	}
	return fmt.Sprintf("%sa %s challenge on this page was NOT solved. %s `nav --json` lists each solver's attempt.", lead, challenge, next)
}

// fileHint reports a navigate that landed on a file shown in a viewer (a PDF, an
// image): the tab displays it, but text and snap read nothing of its contents.
func fileHint(result map[string]any) string {
	raw, ok := result["file"].(map[string]any)
	if !ok {
		return ""
	}
	contentType, _ := raw["contentType"].(string)
	landed := landedURL(result)
	if landed == "" || strings.Contains(landed, "'") {
		landed = "<url>"
	}
	return fmt.Sprintf("this URL is a file (%s), not a web page: text and snap will not show what is in it. "+
		"To save it: pinchtab download '%s' -o <path>", contentType, landed)
}

// pendingSolveCheck is the command the pending hint hands the caller. Waiting for the
// challenge page's title to change returns as soon as the solve lands, capped at the
// server's 30s wait; without a title that quotes safely it falls back to a short sleep.
func pendingSolveCheck(result map[string]any) string {
	title, _ := result["title"].(string)
	if title == "" || strings.Contains(title, "'") {
		return "sleep 15; pinchtab snap"
	}
	literal, _ := json.Marshal(title)
	return fmt.Sprintf("pinchtab wait --fn 'document.title !== %s' --timeout 30000; pinchtab snap", literal)
}

// Navigate returns the tab it landed on, and whether the server opened that
// tab for this navigation.
func Navigate(client *http.Client, base, token string, url string, cmd *cobra.Command) (string, bool) {
	req := buildNavigateRequest(url, cmd)

	if timeoutSeconds, ok := req.body["timeout"].(float64); ok {
		client = navigationHTTPClient(client, timeoutSeconds)
	}

	var hdr http.Header
	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		result, usedFallback := postNavigate(client, base, token, req, false, &hdr)
		// The HINT is what an agent acts on (a pending solve's check command
		// included), so --json carries it rather than dropping it.
		if raw, ok := result["autoSolve"].(map[string]any); ok {
			if hint := autoSolveHint(result); hint != "" {
				raw["hint"] = hint
			}
		}
		if raw, ok := result["file"].(map[string]any); ok {
			raw["hint"] = fileHint(result)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false) // URLs keep their & as &
		enc.SetIndent("", "  ")
		_ = enc.Encode(result)
		resultTabID := tabIDFromNavigateResult(result)
		reportFallbackNewTab(cmd, usedFallback, req.tabID, resultTabID)
		apiclient.SuggestNextAction("navigate", result)
		return resultTabID, tabCreated(hdr)
	}

	result, usedFallback := postNavigate(client, base, token, req, false, &hdr)
	resultTabID := tabIDFromNavigateResult(result)
	reportFallbackNewTab(cmd, usedFallback, req.tabID, resultTabID)
	stdout := navigateStdoutFor(cmd)
	if resultTabID != "" {
		if stdout.tabID {
			fmt.Println(resultTabID)
		} else {
			fmt.Fprintln(os.Stderr, resultTabID)
		}
	}
	if stdout.landed {
		if landed := landedURL(result); landed != "" {
			output.Value(landed)
		}
	}

	printNavigateHints(result)

	if !isIdentifiedCaller(cmd) {
		output.Advisory(cli.NoSessionHint)
	}

	printPostActionOutput(client, base, token, resultTabID, cmd)

	return resultTabID, tabCreated(hdr)
}

// tabCreated reads the server's X-PinchTab-Tab-Created header.
func tabCreated(hdr http.Header) bool {
	return hdr.Get("X-PinchTab-Tab-Created") == "true"
}

func printNavigateHints(result map[string]any) {
	if hint := autoSolveHint(result); hint != "" {
		output.Hint(hint)
	}
	if hint := fileHint(result); hint != "" {
		output.Hint(hint)
	}
}

type navigateStdout struct {
	tabID  bool
	landed bool
}

func navigateStdoutFor(cmd *cobra.Command) navigateStdout {
	captured := tabIDOnly(cmd)
	return navigateStdout{tabID: !captured || !payloadRequested(cmd), landed: !captured}
}

func payloadRequested(cmd *cobra.Command) bool {
	snap, _ := cmd.Flags().GetBool("snap")
	snapDiff, _ := cmd.Flags().GetBool("snap-diff")
	text, _ := cmd.Flags().GetBool("text")
	return snap || snapDiff || text
}

func tabIDOnly(cmd *cobra.Command) bool {
	if only, _ := cmd.Flags().GetBool("print-tab-id"); only {
		return true
	}
	return !stdoutIsTerminal()
}

// stdoutIsTerminal stands in for an environment a test cannot set, so it is a
// var; production reads its result on every non-JSON navigate.
var stdoutIsTerminal = func() bool {
	info, err := os.Stdout.Stat()
	return err == nil && (info.Mode()&os.ModeCharDevice) != 0
}

type navigateRequest struct {
	path               string
	body               map[string]any
	fallbackOnNotFound bool
	// tabID is the tab the request was scoped to, kept so a fallback can name
	// the tab that turned out to be gone. Read once, here, rather than again at
	// the reporting site.
	tabID string
}

func buildNavigateRequest(url string, cmd *cobra.Command) navigateRequest {
	body := map[string]any{"url": url}
	newTab, _ := cmd.Flags().GetBool("new-tab")
	if newTab {
		body["newTab"] = true
	}
	if timeoutSeconds := navigationTimeoutSeconds(cmd); timeoutSeconds > 0 {
		body["timeout"] = timeoutSeconds
	}
	if v, _ := cmd.Flags().GetBool("block-images"); v {
		body["blockImages"] = true
	}
	if v, _ := cmd.Flags().GetBool("block-media"); v {
		body["blockMedia"] = true
	}
	if v, _ := cmd.Flags().GetBool("block-ads"); v {
		body["blockAds"] = true
	}
	if v, _ := cmd.Flags().GetBool("dismiss-banners"); v {
		body["dismissBanners"] = true
	}
	tabID, _ := cmd.Flags().GetString("tab")
	path := "/navigate"
	explicitTab := cmd.Flags().Changed("tab")
	fallbackOnNotFound := false
	// Don't use tab-specific path when creating a new tab. If the tab came from
	// the saved current-tab state file and no longer exists, retry through
	// /navigate so the server can create/select a current tab. Explicit --tab
	// remains strict and surfaces the 404.
	if tabID != "" && !newTab {
		path = "/tabs/" + tabID + "/navigate"
		fallbackOnNotFound = !explicitTab
	}

	return navigateRequest{
		path:               path,
		body:               body,
		fallbackOnNotFound: fallbackOnNotFound,
		tabID:              tabID,
	}
}

func navigationTimeoutSeconds(cmd *cobra.Command) float64 {
	timeoutSeconds, err := cmd.Flags().GetFloat64("timeout")
	if err != nil || timeoutSeconds <= 0 || math.IsNaN(timeoutSeconds) {
		return 0
	}
	if timeoutSeconds > httpx.MaxNavigationTimeout.Seconds() {
		return httpx.MaxNavigationTimeout.Seconds()
	}
	return timeoutSeconds
}

func navigationHTTPClient(client *http.Client, timeoutSeconds float64) *http.Client {
	clone := *client
	clone.Timeout = time.Duration(timeoutSeconds*float64(time.Second)) + httpx.NavigationTransportGrace
	return &clone
}

// postNavigate returns the decoded response and whether the tab-scoped request
// 404'd and was retried unscoped, which is the case the caller has to report.
func postNavigate(client *http.Client, base, token string, req navigateRequest, printResponse bool, hdr *http.Header) (map[string]any, bool) {
	statusCode, respBody, result := apiclient.DoPostQuietWithStatus(client, base, token, req.path, req.body, apiclient.CaptureHeaders(hdr))
	usedFallback := false
	if statusCode == http.StatusNotFound && req.fallbackOnNotFound {
		usedFallback = true
		statusCode, respBody, result = apiclient.DoPostQuietWithStatus(client, base, token, "/navigate", req.body, apiclient.CaptureHeaders(hdr))
	}
	if statusCode >= 400 {
		apiclient.ExitWithAPIError(statusCode, respBody)
	}
	if printResponse {
		return apiclient.PrintAndDecode(respBody), usedFallback
	}
	return result, usedFallback
}

// reportFallbackNewTab says so when the fallback left the caller on a second tab.
//
// The retry drops the tab id, which makes it an unscoped request, and the server's
// published contract for an UNSCOPED navigate is caller-identity dependent
// (docs/endpoints.md): an anonymous caller always gets a new tab — CurrentTabStore
// has no entry for a global scope to adopt — while a session or agent-id caller
// reuses that scope's current tab. So the notice is exactly as narrow as the
// guarantee behind it: anonymous callers, where "a new tab was opened" is a fact
// rather than an inference. An identified caller stays silent because nothing was
// created for it to hear about.
//
// The remedy is deliberately absent: an anonymous navigate already prints
// cli.NoSessionHint, which carries the run-with-a-session advice, and repeating it
// here would be the same guidance twice on one command.
func reportFallbackNewTab(cmd *cobra.Command, usedFallback bool, staleTabID, newTabID string) {
	if !usedFallback || isIdentifiedCaller(cmd) {
		return
	}
	if newTabID == "" {
		output.Hint(fmt.Sprintf("tab %s no longer exists — the server opened a new tab for this navigation", staleTabID))
		return
	}
	output.Hint(fmt.Sprintf("tab %s no longer exists — opened a new tab %s for this navigation", staleTabID, newTabID))
}

// isIdentifiedCaller reports whether the server will see this call as scoped to a session
// or an agent, which is what decides whether an unscoped retry adopts a tab or creates one.
//
// The agent id has TWO provenances and this must agree with the CLI's own resolution, which
// prefers the --agent-id persistent flag over the environment. Reading only the environment
// calls a flag-identified caller anonymous, and the retry then names an ADOPTED tab as newly
// opened — the inverse of the defect the notice exists to report.
func isIdentifiedCaller(cmd *cobra.Command) bool {
	return strings.TrimSpace(os.Getenv("PINCHTAB_SESSION")) != "" ||
		strings.TrimSpace(os.Getenv("PINCHTAB_AGENT_ID")) != "" ||
		agentIDFlag(cmd) != ""
}

// agentIDFlag reads the root's persistent --agent-id off whichever command is running.
//
// Both lookups are needed. Flags() carries the flag only once cobra has parsed and merged
// the persistent set, so a command tree built directly — every test here, and any caller
// that has not executed — sees nil there and finds it through InheritedFlags(). Checking
// only Flags() would leave the guard reading empty in exactly the tests meant to pin it.
//
// A command with no parent has no root flags to inherit, so an absent flag means anonymous
// rather than an error: newNavigateCmd() is built standalone.
func agentIDFlag(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	for _, set := range []*pflag.FlagSet{cmd.Flags(), cmd.InheritedFlags()} {
		if flag := set.Lookup("agent-id"); flag != nil {
			if v := strings.TrimSpace(flag.Value.String()); v != "" {
				return v
			}
		}
	}
	return ""
}

func tabIDFromNavigateResult(result map[string]any) string {
	if tid, ok := result["tabId"].(string); ok && tid != "" {
		return tid
	}
	return ""
}

// appendDismissBannersQuery appends ?dismissBanners=true (or &dismissBanners=true)
// to the given path when the cobra command's --dismiss-banners flag is set.
// Used by /back, /forward, /reload which don't carry a JSON body.
func appendDismissBannersQuery(path string, cmd *cobra.Command) string {
	v, _ := cmd.Flags().GetBool("dismiss-banners")
	if !v {
		return path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "dismissBanners=true"
}
