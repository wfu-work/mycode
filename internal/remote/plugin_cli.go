package remote

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
)

// RunPluginCLI executes `mycode plugin <subcommand>` for headless and local plugin management.
func RunPluginCLI(args []string, version string) error {
	return runPluginCLI(args, version, os.Stdout)
}

func runPluginCLI(args []string, version string, out io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printPluginCLIUsage(out)
		return nil
	}
	sub := args[0]
	rest := args[1:]

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	switch sub {
	case "list":
		fs := flag.NewFlagSet("plugin list", flag.ContinueOnError)
		dataDir := fs.String("data-dir", pluginhost.DefaultDataDir(), "plugin data directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		mgr, err := openCLIPluginManager(ctx, *dataDir)
		if err != nil {
			return err
		}
		defer mgr.Close(ctx)
		list, err := mgr.List(ctx)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "No plugins installed.")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tVERSION\tRUNTIME\tENABLED\tVERIFIED\tSTATE")
		for _, p := range list {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%v\t%s\n", p.ID, p.CurrentVersion, p.Manifest.Runtime, p.Enabled, p.Verified, p.State)
		}
		return tw.Flush()

	case "install":
		fs := flag.NewFlagSet("plugin install", flag.ContinueOnError)
		dataDir := fs.String("data-dir", pluginhost.DefaultDataDir(), "plugin data directory")
		enable := fs.Bool("enable", true, "enable plugin after installation")
		yesGrant := fs.Bool("yes-grant", false, "explicitly grant all permissions declared in manifest")
		upgrade := fs.Bool("upgrade", false, "upgrade existing installation if plugin ID is already installed")
		sha256Hex := fs.String("sha256", "", "optional expected SHA-256 hex digest for remote downloads")
		ghToken := fs.String("github-token", "", "optional GitHub token for private repos or higher API rate limits")
		pluginPick := fs.String("plugin", "", "select a specific plugin ID when a remote release/catalog provides multiple plugins")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: mycode plugin install [--enable] [--yes-grant] [--upgrade] [--sha256 <hex>] [--plugin <id>] <archive.mcpkg | https://... | owner/repo[@tag]>")
		}
		targetArg := strings.TrimSpace(fs.Arg(0))
		mgr, err := openCLIPluginManager(ctx, *dataDir)
		if err != nil {
			return err
		}
		defer mgr.Close(ctx)

		var (
			archivePath = targetArg
			entry       *plugin.CatalogEntry
			source      = "local_file"
			sourceURL   = ""
		)
		_, statErr := os.Stat(targetArg)
		if statErr != nil && pluginhost.LooksLikeRemotePluginSource(targetArg) {
			remoteOpts := pluginhost.RemoteInstallOptions{
				GitHubToken:    *ghToken,
				ExpectedSHA256: *sha256Hex,
			}
			res, rerr := mgr.ResolveRemoteSource(ctx, targetArg, remoteOpts)
			if rerr != nil {
				return rerr
			}
			if len(res.Candidates) == 0 {
				return pluginhost.ErrNoPluginAssetsInRelease
			}
			cand := res.Candidates[0]
			if len(res.Candidates) > 1 {
				wanted := strings.TrimSpace(*pluginPick)
				if wanted == "" {
					ids := make([]string, 0, len(res.Candidates))
					for _, c := range res.Candidates {
						label := c.PluginID
						if label == "" {
							label = c.ArchiveFilename
						}
						ids = append(ids, label)
					}
					return fmt.Errorf("remote source %s offers %d plugins [%s]; re-run with --plugin <id>",
						res.DisplayLabel, len(res.Candidates), strings.Join(ids, ", "))
				}
				found := false
				for _, c := range res.Candidates {
					if c.PluginID == wanted || c.ArchiveFilename == wanted {
						cand = c
						found = true
						break
					}
				}
				if !found {
					return fmt.Errorf("plugin %q not found in remote source %s", wanted, res.DisplayLabel)
				}
			}
			staged, serr := mgr.StageRemoteCandidate(ctx, cand, remoteOpts)
			if serr != nil {
				return serr
			}
			defer mgr.CleanupStagedArchive(staged.StagedPath)
			archivePath = staged.StagedPath
			cp := staged.Entry
			entry = &cp
			source = cp.Source
			sourceURL = cp.SourceURL
			fmt.Fprintf(out, "Resolved %s (sha256=%s, verified=%v)\n", staged.DisplaySource, staged.ArchiveSHA256, cp.Verified)
		} else {
			entry, err = mgr.InspectArchiveFile(archivePath)
			if err != nil {
				return err
			}
		}
		if len(entry.Manifest.Permissions) > 0 && !*yesGrant {
			perms := make([]string, len(entry.Manifest.Permissions))
			for i, p := range entry.Manifest.Permissions {
				perms[i] = string(p)
			}
			return fmt.Errorf("plugin %q requests permissions [%s]; re-run with --yes-grant to approve",
				entry.Manifest.ID, strings.Join(perms, ", "))
		}
		installOpts := pluginhost.InstallOptions{
			Source:             source,
			SourceURL:          sourceURL,
			Enable:             *enable,
			GrantedPermissions: entry.Manifest.Permissions,
			HasGrantedOverride: true,
		}
		var inst *plugin.InstalledPlugin
		if entry.Installed && *upgrade {
			f, ferr := os.Open(archivePath)
			if ferr != nil {
				return ferr
			}
			inst, err = mgr.Upgrade(ctx, entry.Manifest.ID, f, installOpts)
			_ = f.Close()
		} else {
			inst, err = mgr.InstallFromFile(ctx, archivePath, installOpts)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Installed %s@%s (runtime=%s, source=%s, verified=%v, enabled=%v)\n",
			inst.ID, inst.CurrentVersion, inst.Manifest.Runtime, inst.Source, inst.Verified, inst.Enabled)
		return nil

	case "enable", "disable":
		fs := flag.NewFlagSet("plugin "+sub, flag.ContinueOnError)
		dataDir := fs.String("data-dir", pluginhost.DefaultDataDir(), "plugin data directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: mycode plugin %s <plugin-id>", sub)
		}
		id := fs.Arg(0)
		mgr, err := openCLIPluginManager(ctx, *dataDir)
		if err != nil {
			return err
		}
		defer mgr.Close(ctx)
		want := sub == "enable"
		if err := mgr.SetEnabled(ctx, id, want); err != nil {
			return err
		}
		fmt.Fprintf(out, "Plugin %s enabled=%v\n", id, want)
		return nil

	case "rollback":
		fs := flag.NewFlagSet("plugin rollback", flag.ContinueOnError)
		dataDir := fs.String("data-dir", pluginhost.DefaultDataDir(), "plugin data directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: mycode plugin rollback <plugin-id>")
		}
		id := fs.Arg(0)
		mgr, err := openCLIPluginManager(ctx, *dataDir)
		if err != nil {
			return err
		}
		defer mgr.Close(ctx)
		rolled, err := mgr.Rollback(ctx, id)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Rolled back %s to version %s\n", rolled.ID, rolled.CurrentVersion)
		return nil

	case "uninstall":
		fs := flag.NewFlagSet("plugin uninstall", flag.ContinueOnError)
		dataDir := fs.String("data-dir", pluginhost.DefaultDataDir(), "plugin data directory")
		purgeKV := fs.Bool("purge-kv", false, "also delete isolated plugin KV data")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: mycode plugin uninstall [--purge-kv] <plugin-id>")
		}
		id := fs.Arg(0)
		mgr, err := openCLIPluginManager(ctx, *dataDir)
		if err != nil {
			return err
		}
		defer mgr.Close(ctx)
		if err := mgr.Uninstall(ctx, id, *purgeKV); err != nil {
			return err
		}
		fmt.Fprintf(out, "Uninstalled %s (purge_kv=%v)\n", id, *purgeKV)
		return nil

	case "catalog":
		fs := flag.NewFlagSet("plugin catalog", flag.ContinueOnError)
		dataDir := fs.String("data-dir", pluginhost.DefaultDataDir(), "plugin data directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		mgr, err := openCLIPluginManager(ctx, *dataDir)
		if err != nil {
			return err
		}
		defer mgr.Close(ctx)
		entries, err := mgr.ListCatalog(ctx)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			fmt.Fprintln(out, "No catalog plugins found.")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tVERSION\tRUNTIME\tINSTALLED\tSOURCE")
		for _, e := range entries {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%s\n", e.Manifest.ID, e.Manifest.Version, e.Manifest.Runtime, e.Installed, e.Source)
		}
		return tw.Flush()

	case "doctor":
		fs := flag.NewFlagSet("plugin doctor", flag.ContinueOnError)
		dataDir := fs.String("data-dir", pluginhost.DefaultDataDir(), "plugin data directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		mgr, err := openCLIPluginManager(ctx, *dataDir)
		if err != nil {
			return err
		}
		defer mgr.Close(ctx)
		list, err := mgr.List(ctx)
		if err != nil {
			return err
		}
		enabledCount := 0
		verifiedCount := 0
		for _, p := range list {
			if p.Enabled {
				enabledCount++
			}
			if p.Verified {
				verifiedCount++
			}
		}
		fmt.Fprintf(out, "MyCode Plugin Doctor (host=%s)\n", version)
		fmt.Fprintf(out, "  Data dir:  %s\n", *dataDir)
		fmt.Fprintf(out, "  Installed: %d (enabled=%d, verified=%d)\n", len(list), enabledCount, verifiedCount)
		return nil

	default:
		printPluginCLIUsage(out)
		return fmt.Errorf("unknown plugin subcommand %q", sub)
	}
}

func openCLIPluginManager(ctx context.Context, dataDir string) (*pluginhost.Manager, error) {
	// Open in SafeMode so CLI inspection/mutations do not spawn long-lived sidecars or cron loops.
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:     dataDir,
		Role:        plugin.RoleHeadlessServe,
		SafeMode:    true,
		CatalogDirs: pluginhost.DefaultCatalogDirs(),
	})
	if err != nil {
		return nil, err
	}
	if err := mgr.Start(ctx); err != nil {
		_ = mgr.Close(ctx)
		return nil, err
	}
	return mgr, nil
}

func printPluginCLIUsage(out io.Writer) {
	fmt.Fprintln(out, "Usage: mycode plugin <command> [flags]")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Commands:")
	fmt.Fprintln(out, "  list        List installed plugins")
	fmt.Fprintln(out, "  catalog     List available local/bundled catalog .mcpkg plugins")
	fmt.Fprintln(out, "  install     Install a plugin from local .mcpkg, HTTPS URL, or GitHub repo (owner/repo[@tag])")
	fmt.Fprintln(out, "  enable      Enable an installed plugin")
	fmt.Fprintln(out, "  disable     Disable an installed plugin")
	fmt.Fprintln(out, "  rollback    Roll back a plugin to its previous version snapshot")
	fmt.Fprintln(out, "  uninstall   Uninstall a plugin (use --purge-kv to clear KV data)")
	fmt.Fprintln(out, "  doctor      Inspect plugin storage and installation health")
}
