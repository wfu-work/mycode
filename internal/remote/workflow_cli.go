package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"mycode/internal/core/workflow"
)

const workflowUsage = `Usage
  mycode workflow start [flags] FILE
  mycode workflow list [flags]
  mycode workflow show [flags] ID
  mycode workflow cancel [flags] ID
  mycode workflow pause [flags] ID
  mycode workflow resume [flags] ID

Use - for JSON on stdin. The connected host owns execution after start returns.
Flags include --server URL, --token TOKEN, --device NAME and --json.
The server and token default to MYCODE_SERVER_URL and MYCODE_TOKEN.`

// RunWorkflowCLI always talks to an existing host. A transient CLI process
// must not take the workspace lock or cancel a graph when its HTTP call ends.
func RunWorkflowCLI(args []string) error {
	return runWorkflowCLIWithIO(context.Background(), args, os.Stdin, os.Stdout, os.Stderr)
}

func runWorkflowCLIWithIO(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := fmt.Fprintln(out, workflowUsage)
		return err
	}
	sub := args[0]
	fs := flag.NewFlagSet("workflow "+sub, flag.ContinueOnError)
	fs.SetOutput(errOut)
	device := fs.String("device", "", "Target named device")
	server := fs.String("server", "", "MyCode server base URL")
	token := fs.String("token", "", "Bearer auth token")
	asJSON := fs.Bool("json", false, "Output JSON")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	switch sub {
	case "list":
		if fs.NArg() != 0 {
			return errors.New(workflowUsage)
		}
	case "start", "show", "cancel", "pause", "resume":
		if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
			return errors.New(workflowUsage)
		}
	default:
		return errors.New(workflowUsage)
	}
	if sub != "list" && sub != "show" && strings.EqualFold(strings.TrimSpace(os.Getenv("MYCODE_ACCESS")), "readonly") {
		return errors.New("workflow changes are disabled under readonly access")
	}
	base, credential, err := resolveCLITarget(*server, *token, *device)
	if err != nil {
		return err
	}
	if credential == "" {
		return errors.New("workflow requires a paired device or MYCODE_TOKEN")
	}

	var body io.Reader
	method, endpoint := http.MethodGet, strings.TrimRight(base, "/")+"/api/v1/workflows"
	switch sub {
	case "start":
		raw, err := readWorkflowInput(fs.Arg(0), in)
		if err != nil {
			return err
		}
		method, body = http.MethodPost, bytes.NewReader(raw)
	case "show", "cancel", "pause", "resume":
		id := fs.Arg(0)
		if id == "." || id == ".." || strings.Contains(id, "/") {
			return errors.New("invalid workflow ID")
		}
		endpoint += "/" + url.PathEscape(id)
		if sub != "show" {
			method, endpoint = http.MethodPost, endpoint+"/"+sub
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return errors.New("invalid workflow server address")
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Never replay a specification or a cancellation at a redirected URL.
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("contact workflow server: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("workflow %s failed (HTTP %d %s)", sub, res.StatusCode, http.StatusText(res.StatusCode))
	}
	return printWorkflowResponse(out, sub, *asJSON, res.Body)
}

func readWorkflowInput(file string, in io.Reader) ([]byte, error) {
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		in = f
	}
	raw, err := io.ReadAll(io.LimitReader(in, maxWorkflowBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxWorkflowBytes {
		return nil, errors.New("workflow body exceeds 4 MiB")
	}
	// Check the document before transmitting a local file to a remote host.
	var spec workflow.Spec
	if !decodeWorkflowBody(raw, &spec) {
		return nil, errors.New("expected one workflow JSON object with known fields")
	}
	if err := workflow.Validate(spec); err != nil {
		return nil, err
	}
	return raw, nil
}

func printWorkflowResponse(out io.Writer, sub string, asJSON bool, body io.Reader) error {
	dec := json.NewDecoder(io.LimitReader(body, 16<<20))
	switch sub {
	case "cancel":
		var result struct {
			OK bool `json:"ok"`
		}
		if dec.Decode(&result) != nil || !result.OK {
			return errors.New("missing workflow cancellation acknowledgement")
		}
		if asJSON {
			return writePrettyJSON(out, result)
		}
		_, err := fmt.Fprintln(out, "Cancellation requested")
		return err
	case "list":
		var result workflowList
		if dec.Decode(&result) != nil || result.Workflows == nil {
			return errors.New("invalid workflow list")
		}
		if asJSON {
			return writePrettyJSON(out, result.Workflows)
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTATUS\tPRIORITY\tSUCCEEDED\tELAPSED\tTOKENS\tUSD\tTITLE")
		for _, run := range result.Workflows {
			completed := 0
			for _, node := range run.Nodes {
				if node.Status == "succeeded" {
					completed++
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d/%d\t%s\t%d\t%g\t%s\n", run.ID, workflowStatus(run), run.Priority, completed, len(run.Nodes), workflowDuration(run.StartedAt, run.FinishedAt), run.Usage.TotalTokens, run.Usage.CostUSD, run.Title)
		}
		return tw.Flush()
	default:
		var run workflow.Snapshot
		if dec.Decode(&run) != nil || run.ID == "" {
			return errors.New("invalid workflow snapshot")
		}
		if asJSON {
			return writePrettyJSON(out, run)
		}
		fmt.Fprintf(out, "%s  %s  %d tokens  $%g  %s\n", run.ID, workflowStatus(run), run.Usage.TotalTokens, run.Usage.CostUSD, run.Reason)
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "NODE\tAGENT\tSTATUS\tATTEMPTS\tELAPSED\tTOKENS\tUSD\tTHREAD\tREASON")
		for _, n := range run.Nodes {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%d\t%g\t%s\t%s\n", n.ID, n.Provider, n.Status, n.Attempts, workflowDuration(n.StartedAt, n.FinishedAt), n.Usage.TotalTokens, n.Usage.CostUSD, n.ThreadID, n.Reason)
		}
		return tw.Flush()
	}
}

func workflowStatus(run workflow.Snapshot) string {
	if run.Paused {
		return "paused"
	}
	return string(run.Status)
}

func workflowDuration(start, end time.Time) string {
	if start.IsZero() {
		return "-"
	}
	if end.IsZero() {
		end = time.Now()
	}
	return max(0, end.Sub(start)).Round(time.Millisecond).String()
}
