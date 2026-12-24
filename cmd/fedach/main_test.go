package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func testdataAck(name string) string {
	return filepath.Join("..", "..", "testdata", "ack", "raw", name)
}

func TestExitCodeFor(t *testing.T) {
	require.Equal(t, exitOK, exitCodeFor(nil))
	require.Equal(t, exitError, exitCodeFor(io.EOF))
	require.Equal(t, exitReportRejected, exitCodeFor(reportRejectedError{rejected: true}))
	require.Equal(t, exitReportRejected, exitCodeFor(reportRejectedError{fileErrs: 1}))
	require.Equal(t, exitReportRejected, exitCodeFor(reportRejectedError{batchErrs: 2}))
}

func TestWriteAckReport_AcceptedFilesExitZero(t *testing.T) {
	accepted := []string{
		"ACHFAHK673960043AIN202608121534803.ack",
		"achfahk691000134ain20200512085211052.ack",
	}
	for _, name := range accepted {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(testdataAck(name))
			require.NoError(t, err)
			err = writeAckReport(io.Discard, data, name)
			require.NoError(t, err)
			require.Equal(t, exitOK, exitCodeFor(err))
		})
	}
}

func TestWriteAckReport_RejectedOrErrorFilesExitTwo(t *testing.T) {
	cases := []struct {
		name      string
		rejected  bool
		fileErrs  int
		batchErrs int
	}{
		{
			name:      "ACHFAHK673960043AIN202605261654134.ack", // FILE PENDED with error blocks
			rejected:  false,
			fileErrs:  2,
			batchErrs: 1,
		},
		{
			name:      "ACHFAHK673960043AIN202605281447969.ack",
			rejected:  true,
			fileErrs:  2,
			batchErrs: 1,
		},
		{
			name:      "ACHFAHK673960043AIN202608121530761.ack", // FILE PENDED with error blocks
			rejected:  false,
			fileErrs:  2,
			batchErrs: 0,
		},
		{
			name:      "achfahk691000134ain20200512085211959.ack",
			rejected:  true,
			fileErrs:  10,
			batchErrs: 3,
		},
		{
			name:      "file-level-example.ack",
			rejected:  true,
			fileErrs:  2,
			batchErrs: 0,
		},
		{
			name:      "file-multi-batch-level-example.ack",
			rejected:  true,
			fileErrs:  4,
			batchErrs: 4,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := os.ReadFile(testdataAck(tc.name))
			require.NoError(t, err)
			err = writeAckReport(io.Discard, data, tc.name)
			require.Equal(t, exitReportRejected, exitCodeFor(err))

			var rejected reportRejectedError
			require.ErrorAs(t, err, &rejected)
			require.Equal(t, tc.rejected, rejected.rejected)
			require.Equal(t, tc.fileErrs, rejected.fileErrs)
			require.Equal(t, tc.batchErrs, rejected.batchErrs)
		})
	}
}

func TestWriteAckReport_FileRejectedWithoutErrorBlocks(t *testing.T) {
	// Newline-formatted snippet with a FILE REJECTED status line but no
	// I/W error-code records. Exit 2 must still apply.
	data := []byte(" AJ001A01A08052\nC---------------------COUNT-----------------AMOUNT--------\nZ\nD BATCHES: 1 DEBIT: $ 0.00\nEENTRY/ADDENDA: 1 CREDITS: $ 1.00\nZ\nGFILE STATUS: FILE REJECTED WITH FILE LEVEL ERRORS\nZ\nL************************** END OF ACKNOWLEDGEMENT *************************\nZ\n")
	err := writeAckReport(io.Discard, data, "synthetic-rejected.ack")
	require.Equal(t, exitReportRejected, exitCodeFor(err))

	var rejected reportRejectedError
	require.ErrorAs(t, err, &rejected)
	require.True(t, rejected.rejected)
	require.Equal(t, 0, rejected.fileErrs)
	require.Equal(t, 0, rejected.batchErrs)
	require.Contains(t, err.Error(), "FILE REJECTED")
}

func TestRunParseTo_ToolErrorsExitOne(t *testing.T) {
	err := runParseTo(io.Discard, "missing-file.ack")
	require.Error(t, err)
	require.Equal(t, exitError, exitCodeFor(err))
	require.Contains(t, err.Error(), "reading file")

	err = runParseTo(io.Discard, "report.xlsx")
	require.Error(t, err)
	require.Equal(t, exitError, exitCodeFor(err))
	require.Contains(t, err.Error(), "unsupported file extension")

	err = runParseTo(io.Discard, "no-extension")
	require.Error(t, err)
	require.Equal(t, exitError, exitCodeFor(err))
	require.Contains(t, err.Error(), "no extension")
}

func TestCLI_ExitCodes(t *testing.T) {
	run := func(args ...string) (int, error) {
		cmd := newCommand()
		cmd.Writer = io.Discard
		cmd.ErrWriter = io.Discard
		err := cmd.Run(context.Background(), append([]string{"fedach"}, args...))
		return exitCodeFor(err), err
	}

	t.Run("accepted file", func(t *testing.T) {
		code, err := run(testdataAck("ACHFAHK673960043AIN202608121534803.ack"))
		require.NoError(t, err)
		require.Equal(t, exitOK, code)
	})

	t.Run("accepted file via parse", func(t *testing.T) {
		code, err := run("parse", testdataAck("achfahk691000134ain20200512085211052.ack"))
		require.NoError(t, err)
		require.Equal(t, exitOK, code)
	})

	t.Run("rejected documentation sample", func(t *testing.T) {
		code, err := run(testdataAck("file-level-example.ack"))
		require.Equal(t, exitReportRejected, code)
		require.Error(t, err)
		require.Contains(t, err.Error(), "FILE REJECTED")
	})

	t.Run("pended file with error blocks", func(t *testing.T) {
		code, err := run("parse", testdataAck("ACHFAHK673960043AIN202608121530761.ack"))
		require.Equal(t, exitReportRejected, code)
		require.Error(t, err)
		require.Contains(t, err.Error(), "file-level error block")
	})

	t.Run("missing file", func(t *testing.T) {
		code, err := run("does-not-exist.ack")
		require.Equal(t, exitError, code)
		require.Error(t, err)
	})
}

func TestContainsFileRejected(t *testing.T) {
	require.True(t, containsFileRejected([]string{"FILE STATUS: FILE REJECTED WITH FILE LEVEL ERRORS"}, nil))
	require.False(t, containsFileRejected([]string{"FILE STATUS: FILE ACCEPTED WITH NO ERRORS"}, nil))
	require.False(t, containsFileRejected([]string{"FILE STATUS: FILE PENDED WITH FILE LEVEL ERRORS"}, nil))
}

func TestReportRejectedErrorMessage(t *testing.T) {
	require.Equal(t, "report contains FILE REJECTED", reportRejectedError{rejected: true}.Error())
	require.Equal(t, "report contains 2 file-level error block(s)", reportRejectedError{fileErrs: 2}.Error())
	require.Equal(t,
		"report contains FILE REJECTED and 2 file-level error block(s) and 1 batch-level error block(s)",
		reportRejectedError{rejected: true, fileErrs: 2, batchErrs: 1}.Error())
}

func TestCLI_HelpStillExitsZero(t *testing.T) {
	cmd := newCommand()
	var buf bytes.Buffer
	cmd.Writer = &buf
	cmd.ErrWriter = io.Discard
	err := cmd.Run(context.Background(), []string{"fedach", "--help"})
	require.NoError(t, err)
	require.Equal(t, exitOK, exitCodeFor(err))
	require.Contains(t, buf.String(), "Exit code 2")
}

func TestCLI_VersionStillExitsZero(t *testing.T) {
	cmd := newCommand()
	var buf bytes.Buffer
	cmd.Writer = &buf
	cmd.ErrWriter = io.Discard
	err := cmd.Run(context.Background(), []string{"fedach", "--version"})
	require.NoError(t, err)
	require.Equal(t, exitOK, exitCodeFor(err))
	require.Contains(t, buf.String(), "dev")
}

func TestWriteAckReport_InvalidFilesExitOne(t *testing.T) {
	dir := t.TempDir()
	valid, err := os.ReadFile(testdataAck("achfahk691000134ain20200512085211052.ack"))
	require.NoError(t, err)

	cases := map[string][]byte{
		"empty.ack":          {},
		"garbage.ack":        []byte("hello world\n"),
		"truncated.ack":      valid[:300],
		"half-truncated.ack": valid[:1800],
		"lowercased.ack":     bytes.ToLower(valid),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			require.NoError(t, os.WriteFile(path, data, 0o600))

			err := writeAckReport(io.Discard, data, path)
			require.Error(t, err)
			require.Equal(t, exitError, exitCodeFor(err))

			cmd := newCommand()
			cmd.Writer = io.Discard
			cmd.ErrWriter = io.Discard
			err = cmd.Run(context.Background(), []string{"fedach", path})
			require.Error(t, err)
			require.Equal(t, exitError, exitCodeFor(err))
		})
	}
}

func TestWriteAckReport_RawTestdataStaysValid(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "ack", "raw", "*.ack"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, path := range files {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		err = writeAckReport(io.Discard, data, path)
		require.NotEqualf(t, exitError, exitCodeFor(err), "%s: %v", path, err)
	}
}

func TestCLI_UnknownCommandExitsNonZero(t *testing.T) {
	cmd := newCommand()
	var buf bytes.Buffer
	cmd.Writer = &buf
	cmd.ErrWriter = io.Discard
	err := cmd.Run(context.Background(), []string{"fedach", "bogus"})
	require.Error(t, err)
	require.Equal(t, exitError, exitCodeFor(err))
	require.Contains(t, err.Error(), "unknown command")

	// No arguments still prints help and exits 0.
	cmd = newCommand()
	cmd.Writer = io.Discard
	cmd.ErrWriter = io.Discard
	require.NoError(t, cmd.Run(context.Background(), []string{"fedach"}))
}

func TestCLIVersion(t *testing.T) {
	require.Equal(t, "v1.2.3", cliVersion("v1.2.3", func() string { return "v9.9.9" }))
	require.Equal(t, "v0.3.3", cliVersion("", func() string { return "v0.3.3" }))
	require.Equal(t, "dev", cliVersion("", func() string { return "(devel)" }))
	require.Equal(t, "dev", cliVersion("", func() string { return "" }))
}
