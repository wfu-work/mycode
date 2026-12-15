package main

import (
	"fmt"
	"log"
	"os"

	"mycode/internal/remote"
)

// version is overridden at release build time via -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

func main() {
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "--version", "-version", "-v":
			fmt.Printf("mycode-serve %s\n", version)
			return
		case "workspace":
			if err := remote.RunWorkspaceCLI(args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "relay":
			if err := remote.RunRelayCLI(args[1:], version); err != nil {
				log.Fatal(err)
			}
			return
		case "plugin":
			if err := remote.RunPluginCLI(args[1:], version); err != nil {
				log.Fatal(err)
			}
			return
		case "mcp":
			if err := remote.RunMCPCLI(args[1:], version); err != nil {
				log.Fatal(err)
			}
			return
		case "workflow":
			if err := remote.RunWorkflowCLI(args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "threads":
			if err := remote.RunThreadsCLI(args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "run":
			if err := remote.RunRunCLI(args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "say":
			if err := remote.RunSayCLI(args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "devices":
			if err := remote.RunDevicesCLI(args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "peers":
			if err := remote.RunPeersCLI(args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "ask":
			if err := remote.RunAskCLI(args[1:]); err != nil {
				log.Fatal(err)
			}
			return
		case "serve":
			// Accept an optional leading "serve" subcommand so scripts and launchd plists
			// written for `mycode serve ...` also work with `mycode-serve`.
			args = args[1:]
		}
	}

	if err := remote.RunServeCLI(args, version); err != nil {
		log.Fatal(err)
	}
}
