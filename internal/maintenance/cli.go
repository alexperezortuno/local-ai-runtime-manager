package maintenance

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"

	"local-ai-runtime/internal/config"
)

const (
	formatText = "text"
	formatJSON = "json"
)

// Run executes maintenance inspect/cleanup without starting any LARM service
// or backend process.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printUsage(stderr)
		if len(args) == 1 {
			return 0
		}
		return 2
	}
	command := args[0]
	if command != "inspect" && command != "cleanup" {
		return usageError(stdout, stderr, formatText, fmt.Sprintf("unknown maintenance command %q", command))
	}
	flags := flag.NewFlagSet("larm maintenance "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", defaultConfigPath(), "path to LARM YAML config")
	outputFormat := flags.String("format", formatText, "output format: text or json")
	apply := flags.Bool("apply", false, "authorize effective deletion (currently rejected without global exclusion)")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printCommandUsage(stderr, command)
			return 0
		}
		return usageError(stdout, stderr, *outputFormat, err.Error())
	}
	if *outputFormat != formatText && *outputFormat != formatJSON {
		return usageError(stdout, stderr, *outputFormat, "format must be text or json")
	}
	if command == "inspect" && *apply {
		return usageError(stdout, stderr, *outputFormat, "--apply is valid only with maintenance cleanup")
	}
	if flags.NArg() != 0 {
		return usageError(stdout, stderr, *outputFormat, "unexpected argument "+strconv.Quote(flags.Arg(0)))
	}

	cfg, validation := config.LoadReadOnlyReport(*configPath)
	if validation.HasErrors() {
		return writeLoadError(stdout, stderr, *outputFormat, *configPath, validation)
	}
	var report Report
	if command == "inspect" {
		report = Inspect(*configPath, cfg)
	} else {
		report = Cleanup(*configPath, cfg, *apply)
	}
	if *outputFormat == formatJSON {
		if err := writeJSON(stdout, report); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
	} else {
		writeText(stdout, report)
	}
	if len(report.Errors) != 0 || len(report.RejectionReasons) != 0 {
		return 1
	}
	return 0
}

func defaultConfigPath() string {
	if value := os.Getenv("LARM_CONFIG"); value != "" {
		return value
	}
	return "configs/models.yaml"
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: larm maintenance <inspect|cleanup> --config PATH [--format text|json] [--apply]")
	_, _ = fmt.Fprintln(w, "  inspect               inspect known temporary files without side effects")
	_, _ = fmt.Fprintln(w, "  cleanup               dry-run by default; --apply is rejected without safe exclusion")
}

func printCommandUsage(w io.Writer, command string) {
	_, _ = fmt.Fprintf(w, "usage: larm maintenance %s --config PATH [--format text|json]", command)
	if command == "cleanup" {
		_, _ = fmt.Fprint(w, " [--apply]")
	}
	_, _ = fmt.Fprintln(w)
}

func usageError(stdout, stderr io.Writer, outputFormat, message string) int {
	if outputFormat == formatJSON {
		_ = writeJSON(stdout, map[string]any{
			"command": "maintenance",
			"error":   map[string]string{"code": "usage", "message": message},
		})
	} else {
		_, _ = fmt.Fprintln(stderr, "ERROR\t"+message)
	}
	return 2
}

func writeLoadError(stdout, stderr io.Writer, outputFormat, path string, report config.ValidationReport) int {
	if outputFormat == formatJSON {
		if err := writeJSON(stdout, map[string]any{
			"command":  "maintenance",
			"config":   path,
			"valid":    false,
			"errors":   report.Errors,
			"warnings": report.Warnings,
		}); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
		}
	} else {
		_, _ = fmt.Fprintf(stdout, "VALID\tFAIL\nCONFIG\t%s\n", path)
		for _, issue := range report.Errors {
			_, _ = fmt.Fprintf(stdout, "ERROR\t%s\t%s\t%s\n", issue.Code, issue.Path, issue.Message)
		}
	}
	return 1
}

func writeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func writeText(w io.Writer, report Report) {
	_, _ = fmt.Fprintf(w, "COMMAND\t%s\nDRY_RUN\t%t\n", report.Command, report.DryRun)
	_, _ = fmt.Fprintf(w, "EXCLUSION\t%s\t%s\n", report.Exclusion.Mechanism, report.Exclusion.Reason)
	for _, file := range report.Files {
		_, _ = fmt.Fprintf(w, "FILE\t%s\t%s\t%d\t%s\t%s\n", file.Classification, file.Type, file.Size, file.Path, file.Reason)
	}
	for _, path := range report.Eligible {
		_, _ = fmt.Fprintln(w, "ELIGIBLE\t"+path)
	}
	for _, omitted := range report.Omitted {
		_, _ = fmt.Fprintf(w, "OMITTED\t%s\t%s\n", omitted.Path, omitted.Reason)
	}
	for _, err := range report.Errors {
		_, _ = fmt.Fprintf(w, "ERROR\t%s\t%s\t%s\n", err.Stage, err.Path, err.Error)
	}
	_, _ = fmt.Fprintf(w, "SUMMARY\tinspected=%d eligible=%d potential_bytes=%d deleted=%d deleted_bytes=%d\n", report.FilesInspected, len(report.Eligible), report.BytesPotential, len(report.Deleted), report.BytesDeleted)
}
