// Package main implements the fedach command-line tool.
//
// It provides utilities for inspecting and parsing various FedACH /
// FedPayments Reporter output files. The tool dispatches based on file
// extension so it can grow to support .ack, .xlsx, PDF, and other report
// formats over time.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	fedach "github.com/moov-io/fedach"
	"github.com/urfave/cli/v3"

	"github.com/moov-io/fedach/pkg/ack"
)

// CLI exit codes. 0 and 1 keep their previous meaning. 2 is a behavior
// change: earlier releases exited 0 after a successful parse even when
// the report contained FILE REJECTED or error blocks.
const (
	exitOK             = 0
	exitError          = 1 // missing file, unsupported type, or other tool error
	exitReportRejected = 2 // parsed report contains FILE REJECTED or error blocks
)

const fileRejectedText = "FILE REJECTED"

// reportRejectedError is returned after a successful parse when the ACK
// report contains a FILE REJECTED status or one or more error blocks.
type reportRejectedError struct {
	fileErrs  int
	batchErrs int
	rejected  bool
}

func (e reportRejectedError) Error() string {
	var parts []string
	if e.rejected {
		parts = append(parts, fileRejectedText)
	}
	if e.fileErrs > 0 {
		parts = append(parts, fmt.Sprintf("%d file-level error block(s)", e.fileErrs))
	}
	if e.batchErrs > 0 {
		parts = append(parts, fmt.Sprintf("%d batch-level error block(s)", e.batchErrs))
	}
	if len(parts) == 0 {
		return "report contains FILE REJECTED or error blocks"
	}
	return "report contains " + strings.Join(parts, " and ")
}

func exitCodeFor(err error) int {
	if err == nil {
		return exitOK
	}
	var rejected reportRejectedError
	if errors.As(err, &rejected) {
		return exitReportRejected
	}
	return exitError
}

func main() {
	if err := newCommand().Run(context.Background(), os.Args); err != nil {
		code := exitCodeFor(err)
		if code == exitReportRejected {
			fmt.Fprintln(os.Stderr, err)
		} else {
			fmt.Fprintln(os.Stderr, "Error:", err)
		}
		os.Exit(code)
	}
}

func newCommand() *cli.Command {
	// go install and a plain go build do not stamp fedach.Version.
	// urfave/cli only registers --version when Version is non-empty,
	// so fall back to "dev" in that case. make build and goreleaser
	// still overwrite fedach.Version via ldflags.
	version := cliVersion(fedach.Version, readBuildVersion)

	return &cli.Command{
		Name:    "fedach",
		Usage:   "FedPayments Reporter FAHK/ACK file inspection tools",
		Version: version,
		Description: `fedach inspects FedPayments Reporter FAHK/ACK acknowledgement
reports (Acknowledgement of ACH File Deposits).

It does not look up or validate ACH routing numbers. For the FedACH
participant directory, use moov-io/fed.

It inspects the file extension and routes to the appropriate parser
(ack is the first supported format).

Exit codes:
  0  the report was parsed and has no FILE REJECTED status and no error blocks
  1  the tool could not parse the file (missing file, unsupported type, or other tool error)
  2  the report was parsed and contains FILE REJECTED or one or more error blocks

Exit code 2 is a behavior change. Earlier releases exited 0 after a
successful parse, even when the report was rejected or contained error blocks.`,
		Commands: []*cli.Command{
			parseCommand(),
		},
		// Allow `fedach somefile.ack` as a convenient shorthand for
		// `fedach parse somefile.ack` when the argument is a file we support.
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() > 0 {
				f := cmd.Args().First()
				// Only treat it as a file if it looks like one that exists
				// or has a known extension. Otherwise fall through to help.
				if _, err := os.Stat(f); err == nil || hasKnownExtension(f) {
					return runParse(f)
				}
			}
			if cmd.NArg() > 0 {
				// An argument that is not a file we support is an unknown
				// subcommand. Report it and exit non-zero.
				_ = cli.ShowAppHelp(cmd)
				return fmt.Errorf("unknown command %q", cmd.Args().First())
			}
			return cli.ShowAppHelp(cmd)
		},
	}
}

// readBuildVersion returns the module version recorded by the Go toolchain,
// or an empty string when none is available.
func readBuildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.Main.Version
	}
	return ""
}

// cliVersion picks the version that --version prints. A version stamped by
// ldflags wins. Otherwise the module version from the build info is used, so
// that "go install github.com/moov-io/fedach/cmd/fedach@latest" reports the
// released version. Builds without module version information report
// "(devel)" or nothing and fall back to "dev".
func cliVersion(stamped string, buildVersion func() string) string {
	if stamped != "" {
		return stamped
	}
	if v := buildVersion(); v != "" && v != "(devel)" {
		return v
	}
	return "dev"
}

func parseCommand() *cli.Command {
	return &cli.Command{
		Name:      "parse",
		Aliases:   []string{"p"},
		Usage:     "Parse a report file and display its logical structure",
		ArgsUsage: "<file>",
		Description: `Reads the given report file, determines its type from the
file extension, and prints a human-readable view of the logical
records / lines it contains.

Currently supported extensions:
  .ack   - FedACH FAHK Acknowledgement of ACH File Deposits reports

Exit codes:
  0  the report was parsed and has no FILE REJECTED status and no error blocks
  1  the tool could not parse the file (missing file, unsupported type, or other tool error)
  2  the report was parsed and contains FILE REJECTED or one or more error blocks

Exit code 2 is a behavior change. Earlier releases exited 0 after a
successful parse, even when the report was rejected or contained error blocks.`,
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() < 1 {
				return fmt.Errorf("parse requires a file argument (e.g. fedach parse report.ack)")
			}
			return runParse(cmd.Args().First())
		},
	}
}

// hasKnownExtension reports whether the path has an extension we can
// eventually handle. Used by the root action for the convenient shorthand.
func hasKnownExtension(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".ack":
		return true
	// Add more as support is implemented:
	// case ".xlsx", ".xls":
	//     return true
	default:
		return false
	}
}

// runParse is the core dispatcher. It inspects the file extension first
// (so we give a clear "unsupported type" error even for nonexistent files),
// then reads the bytes and delegates to the type-specific handler.
func runParse(path string) error {
	return runParseTo(os.Stdout, path)
}

func runParseTo(w io.Writer, path string) error {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return fmt.Errorf("file %q has no extension; cannot determine report type", path)
	}

	var handler func(io.Writer, []byte, string) error
	switch ext {
	case ".ack":
		handler = writeAckReport
	// Future handlers (examples of how to grow support):
	// case ".xlsx", ".xls":
	//     handler = handleExcelReport
	// case ".pdf":
	//     handler = handlePDFReport
	default:
		return fmt.Errorf("unsupported file extension %q (supported: .ack)", ext)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading file: %w", err)
	}

	return handler(w, data, path)
}

// validateAckReport reports an error when data does not look like an ACK
// report. A valid report contains the AJ001A01A08052 report header, a
// file-level COUNT section, and the "END OF ACKNOWLEDGEMENT" line. Without
// this check, empty, garbage, truncated, or lowercased files would parse to
// zero records and look accepted.
func validateAckReport(data []byte, recs []ack.Record) error {
	if !bytes.Contains(data, []byte(ackReportHeader)) {
		return fmt.Errorf("missing %s report header", ackReportHeader)
	}
	if _, err := ack.ParseFileTotals(recs); err != nil {
		return err
	}
	if !bytes.Contains(data, []byte(ackReportEnd)) {
		return fmt.Errorf("missing %s trailer (file may be truncated)", ackReportEnd)
	}
	return nil
}

// ackReportEnd is the text on the last content line of every FAHK ACK report.
const ackReportEnd = "END OF ACKNOWLEDGEMENT"

// ackReportHeader is the report identifier at the start of every FAHK ACK report.
const ackReportHeader = "AJ001A01A08052"

// writeAckReport pretty-prints a FAHK .ack file. It returns
// reportRejectedError when the report contains FILE REJECTED or error
// blocks, after the usual output has been written.
func writeAckReport(w io.Writer, data []byte, path string) error {
	// Two views are useful:
	//   1. SplitLines — the reconstructed visual report lines (what a human
	//      would have seen on screen or in the PDF/Excel version).
	//   2. Split — the individual tagged logical records (A/B/C/I/J/K/W/X/Y/Z etc.)
	//      which are the foundation for future semantic parsing.
	recs := ack.Split(data)
	if err := validateAckReport(data, recs); err != nil {
		return fmt.Errorf("%s is not a valid ACK report: %w", path, err)
	}
	lines := ack.SplitLines(data)

	fmt.Fprintf(w, "File:     %s\n", path)
	fmt.Fprintf(w, "Type:     ACK (FAHK - Acknowledgement of ACH File Deposits)\n")
	fmt.Fprintf(w, "Size:     %d bytes\n", len(data))
	fmt.Fprintf(w, "Records:  %d tagged logical records\n", len(recs))
	fmt.Fprintf(w, "Lines:    %d reconstructed visual lines\n\n", len(lines))

	// Show the reconstructed visual report first — this is the most
	// immediately useful output for a human.
	fmt.Fprintln(w, "=== Reconstructed Visual Lines ===")
	for i, line := range lines {
		fmt.Fprintf(w, "%3d: %s\n", i+1, line)
	}

	// Also show a compact summary of the tagged records (helpful for
	// developers working on stage-2 semantic parsers).
	fmt.Fprintln(w, "\n=== Tagged Logical Records (first 20) ===")
	limit := len(recs)
	if limit > 20 {
		limit = 20
	}
	for i := 0; i < limit; i++ {
		r := recs[i]
		preview := string(r.Content)
		if len(preview) > 70 {
			preview = preview[:67] + "..."
		}
		fmt.Fprintf(w, "  [%c] %s\n", r.Prefix, preview)
	}
	if len(recs) > 20 {
		fmt.Fprintf(w, "  ... (%d more records)\n", len(recs)-20)
	}

	// If there were error blocks, surface them prominently.
	fileErrs, batchErrs := ack.FindErrorBlocks(recs)
	if len(fileErrs) > 0 || len(batchErrs) > 0 {
		fmt.Fprintf(w, "\n=== Error Blocks Detected ===\n")
		fmt.Fprintf(w, "  File-level errors (I/J/K/Z): %d\n", len(fileErrs))
		for _, fileErr := range fileErrs {
			fmt.Fprintf(w, "    %s\n", ack.FormatErrorBlock(fileErr))
		}

		fmt.Fprintf(w, "  Batch-level errors (W/X/Y/Z): %d\n", len(batchErrs))
		for _, batchErr := range batchErrs {
			fmt.Fprintf(w, "    %s\n", ack.FormatErrorBlock(batchErr))
		}
	}

	rejected := containsFileRejected(lines, recs)
	if rejected || len(fileErrs) > 0 || len(batchErrs) > 0 {
		return reportRejectedError{
			fileErrs:  len(fileErrs),
			batchErrs: len(batchErrs),
			rejected:  rejected,
		}
	}
	return nil
}

// containsFileRejected reports whether the reconstructed lines or tagged
// records include the FILE REJECTED status text from a FedPayments
// Reporter acknowledgement.
func containsFileRejected(lines []string, recs []ack.Record) bool {
	for _, line := range lines {
		if strings.Contains(line, fileRejectedText) {
			return true
		}
	}
	for _, r := range recs {
		if strings.Contains(string(r.Content), fileRejectedText) {
			return true
		}
	}
	return false
}
