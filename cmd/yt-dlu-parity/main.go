// Command yt-dlu-parity compares registered yt-dlu extractors against a
// reference supportedsites.md file and prints a JSON or Markdown report.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/TheSlopMachine/yt-dlu/extractor"
	"github.com/TheSlopMachine/yt-dlu/extractor/builtin"
	"github.com/TheSlopMachine/yt-dlu/internal/parity"
)

func main() {
	referencePath := flag.String("sites", "", "path to reference supportedsites.md (read-only)")
	outputFormat := flag.String("format", "markdown", "output format: markdown or json")
	topGaps := flag.Int("top-gaps", 30, "maximum unmatched entries to list (0 for all)")
	flag.Parse()

	if *referencePath == "" {
		fmt.Fprintln(os.Stderr, "yt-dlu-parity: -sites <path-to-supportedsites.md> is required")
		os.Exit(2)
	}

	entries, err := parity.ParseFile(*referencePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "yt-dlu-parity: %v\n", err)
		os.Exit(1)
	}

	registry := extractor.NewRegistry()
	if err := builtin.RegisterAll(registry); err != nil {
		fmt.Fprintf(os.Stderr, "yt-dlu-parity: register built-ins: %v\n", err)
		os.Exit(1)
	}

	report := parity.Compare(entries, registry.Sites(), *topGaps)

	switch *outputFormat {
	case "json":
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "yt-dlu-parity: marshal json: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(string(encoded))
	case "markdown", "md":
		fmt.Print(report.FormatMarkdown())
	default:
		fmt.Fprintf(os.Stderr, "yt-dlu-parity: unsupported format %q (use markdown or json)\n", *outputFormat)
		os.Exit(2)
	}
}
