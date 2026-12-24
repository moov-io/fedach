package ack

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseFileTotals(t *testing.T) {
	// Expected values taken from the first COUNT section in each raw file
	// (file-level summary, located via the -----COUNT-----AMOUNT----- header).
	cases := []struct {
		name string
		file string
		want FileTotals
	}{
		{
			name: "production file with 1 batch",
			file: "ACHFAHK673960043AIN202605261654134.ack",
			want: FileTotals{Batches: 1, Entries: 1, DebitTotal: 0, CreditTotal: 32145},
		},
		{
			name: "production file pended with file-level errors",
			file: "ACHFAHK673960043AIN202608121530761.ack",
			want: FileTotals{Batches: 1, Entries: 2, DebitTotal: 101, CreditTotal: 101},
		},
		{
			name: "production file accepted with no errors",
			file: "ACHFAHK673960043AIN202608121534803.ack",
			want: FileTotals{Batches: 1, Entries: 2, DebitTotal: 101, CreditTotal: 101},
		},
		{
			name: "production file with 1 batch (variant)",
			file: "ACHFAHK673960043AIN202605281447969.ack",
			want: FileTotals{Batches: 1, Entries: 1, DebitTotal: 0, CreditTotal: 32145},
		},
		{
			name: "production accepted file 5 batches",
			file: "achfahk691000134ain20200512085211052.ack",
			want: FileTotals{Batches: 5, Entries: 54, DebitTotal: 16839098, CreditTotal: 3938524},
		},
		{
			name: "production file with file-level errors",
			file: "achfahk691000134ain20200512085211959.ack",
			want: FileTotals{Batches: 6, Entries: 54, DebitTotal: 16080598, CreditTotal: 2940024},
		},
		{
			name: "Fed doc example - file-level errors page",
			file: "file-level-example.ack",
			want: FileTotals{Batches: 10081, Entries: 10384, DebitTotal: 739193503, CreditTotal: 345563718},
		},
		{
			name: "Fed doc example - multi-batch",
			file: "file-multi-batch-level-example.ack",
			want: FileTotals{Batches: 4, Entries: 396, DebitTotal: 3296034, CreditTotal: 8003806},
		},
	}

	rawDir := filepath.Join("..", "..", "testdata", "ack", "raw")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(rawDir, tc.file)
			data, err := os.ReadFile(path)
			require.NoError(t, err)

			recs := Split(data)
			require.NotEmpty(t, recs)

			got, err := ParseFileTotals(recs)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseFileTotals_Empty(t *testing.T) {
	got, err := ParseFileTotals(nil)
	require.ErrorContains(t, err, "no COUNT section found")
	require.Equal(t, FileTotals{}, got)

	got, err = ParseFileTotals([]Record{})
	require.ErrorContains(t, err, "no COUNT section found")
	require.Equal(t, FileTotals{}, got)
}

func TestParseAmountRejectsNonNumericDollars(t *testing.T) {
	_, err := parseAmount("abc.50")
	require.Error(t, err)
	_, err = parseAmount("12x")
	require.Error(t, err)
	got, err := parseAmount("10.50")
	require.NoError(t, err)
	require.Equal(t, int64(1050), got)
}

func totalsRecords(content string) []Record {
	return []Record{{Prefix: content[0], Content: []byte(content)}}
}

func TestParseFileTotals_Layouts(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    FileTotals
	}{
		{
			name:    "dashed header",
			content: "A---COUNT---AMOUNT---\nBATCHES: 2 DEBIT: $10.50\nENTRY/ADDENDA: 3 CREDITS: $20.25",
			want:    FileTotals{Batches: 2, Entries: 3, DebitTotal: 1050, CreditTotal: 2025},
		},
		{
			name:    "thousands separators and spaced dollar sign",
			content: "A---COUNT---AMOUNT---\nBATCHES: 1,234 DEBIT: $ 1,234.56\nENTRY/ADDENDA: 5,678 CREDITS: $ 7,890.12",
			want:    FileTotals{Batches: 1234, Entries: 5678, DebitTotal: 123456, CreditTotal: 789012},
		},
		{
			name:    "no dashed header falls back to the first COUNT mention",
			content: "A COUNT\nBATCHES: 1 DEBIT: 1.00\nENTRY/ADDENDA: 2 CREDITS: 3.00",
			want:    FileTotals{Batches: 1, Entries: 2, DebitTotal: 100, CreditTotal: 300},
		},
		{
			name:    "values before the first COUNT section are ignored",
			content: "A BATCHES: 9 DEBIT: 9.00\n---COUNT---AMOUNT---\nBATCHES: 1 DEBIT: 1.00\nENTRY/ADDENDA: 2 CREDITS: 3.00",
			want:    FileTotals{Batches: 1, Entries: 2, DebitTotal: 100, CreditTotal: 300},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseFileTotals(totalsRecords(tc.content))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestParseFileTotals_Errors(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "no COUNT section",
			content: "A nothing to see here",
			wantErr: "no COUNT section found",
		},
		{
			name:    "COUNT mention without BATCHES",
			content: "A COUNT only",
			wantErr: "no COUNT section found",
		},
		{
			name:    "BATCHES mention without COUNT",
			content: "A BATCHES only",
			wantErr: "no COUNT section found",
		},
		{
			name:    "BATCHES line missing",
			content: "A---COUNT---AMOUNT---\nENTRY/ADDENDA: 3 CREDITS: $20.25",
			wantErr: "BATCHES line not found in first COUNT section",
		},
		{
			name:    "ENTRY/ADDENDA line missing",
			content: "A---COUNT---AMOUNT---\nBATCHES: 2 DEBIT: $10.50",
			wantErr: "ENTRY/ADDENDA line not found in first COUNT section",
		},
		{
			name:    "BATCHES count out of range",
			content: "A---COUNT---AMOUNT---\nBATCHES: 99999999999999999999 DEBIT: $10.50\nENTRY/ADDENDA: 3 CREDITS: $20.25",
			wantErr: "parsing BATCHES count",
		},
		{
			name:    "ENTRY/ADDENDA count out of range",
			content: "A---COUNT---AMOUNT---\nBATCHES: 2 DEBIT: $10.50\nENTRY/ADDENDA: 99999999999999999999 CREDITS: $20.25",
			wantErr: "parsing ENTRY/ADDENDA count",
		},
		{
			name:    "DEBIT dollars out of range",
			content: "A---COUNT---AMOUNT---\nBATCHES: 2 DEBIT: $99999999999999999999.50\nENTRY/ADDENDA: 3 CREDITS: $20.25",
			wantErr: "parsing DEBIT total",
		},
		{
			name:    "CREDITS dollars out of range",
			content: "A---COUNT---AMOUNT---\nBATCHES: 2 DEBIT: $10.50\nENTRY/ADDENDA: 3 CREDITS: $99999999999999999999.25",
			wantErr: "parsing CREDITS total",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseFileTotals(totalsRecords(tc.content))
			require.ErrorContains(t, err, tc.wantErr)
			require.Equal(t, FileTotals{}, got)
		})
	}
}

func TestParseCountAndAmount(t *testing.T) {
	count, err := parseCount("1,234")
	require.NoError(t, err)
	require.Equal(t, 1234, count)

	count, err = parseCount(",")
	require.NoError(t, err)
	require.Equal(t, 0, count)

	amount, err := parseAmount("1,234.5")
	require.NoError(t, err)
	require.Equal(t, int64(123450), amount)

	amount, err = parseAmount("7")
	require.NoError(t, err)
	require.Equal(t, int64(700), amount)

	amount, err = parseAmount("0.00")
	require.NoError(t, err)
	require.Equal(t, int64(0), amount)

	_, err = parseAmount("5.x1")
	require.Error(t, err)
}
