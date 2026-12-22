// Copyright (c) 2024 Neomantra Corp
//
// NOTE: this may incur billing, handle with care!
//

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/NimbleMarkets/dbn-go"
	dbn_hist "github.com/NimbleMarkets/dbn-go/hist"
	dbn_file "github.com/NimbleMarkets/dbn-go/internal/file"
	dbn_tui "github.com/NimbleMarkets/dbn-go/internal/tui"
	"github.com/NimbleMarkets/dbn-go/internal/version"
	"github.com/dustin/go-humanize"
	"github.com/relvacode/iso8601"
	"github.com/segmentio/encoding/json"
	"github.com/spf13/cobra"
)

///////////////////////////////////////////////////////////////////////////////

const defaultMaxActiveDownloads = 4

var (
	databentoApiKey     string
	databentoApiKeyFile string

	dataset   string
	schemaStr string

	allSymbols  bool
	symbolsFile string

	stypeIn  dbn.SType = dbn.SType_RawSymbol
	stypeOut dbn.SType = dbn.SType_InstrumentId

	outputFile string
	emitJSON   bool // emit json from responses

	encoding    dbn.Encoding    = dbn.Encoding_Dbn
	compression dbn.Compression = dbn.Compress_ZStd

	maxActiveDownloads int = defaultMaxActiveDownloads

	jobID       string
	stateFilter string

	downloadOutputDir string
	downloadFilename  string

	startTimeArg string
	endTimeArg   string

	useForce bool
)

// getMetadataQueryParams returns a MetadataQueryParams struct based on CLI globals and the given symbols.
func getMetadataQueryParams(symbols []string) dbn_hist.MetadataQueryParams {
	return dbn_hist.MetadataQueryParams{
		Dataset:   dataset,
		Symbols:   symbols,
		Schema:    schemaStr,
		DateRange: requireDateRange(),
		Mode:      dbn_hist.FeedMode_Historical,
		StypeIn:   stypeIn,
		Limit:     -1,
	}
}

// SubmitJobParams returns a MetadataQueryParams struct based on CLI globals and the given symbols.
func getSubmitJobParams(symbols []string) dbn_hist.SubmitJobParams {
	symbolsStr := strings.Join(symbols, ",")
	schema, _ := dbn.SchemaFromString(schemaStr)
	return dbn_hist.SubmitJobParams{
		Dataset:     dataset,
		Symbols:     symbolsStr,
		Schema:      schema,
		DateRange:   requireDateRange(),
		Encoding:    encoding,
		Compression: compression,
		Delivery:    dbn_hist.Delivery_Download,
		StypeIn:     stypeIn,
		StypeOut:    stypeOut,
	}
}

// Returns a list of symbols from the command line arguments, or otherwise exits with an error.
// If --all is set, returns ["ALL_SYMBOLS"].  Also handles loading from a symbol file.
func requireSymbolArgs(args []string) []string {
	if allSymbols {
		return []string{"ALL_SYMBOLS"}
	}
	result := args

	if symbolsFile != "" {
		symbols, err := loadSymbolFile(symbolsFile)
		requireNoError(err)
		result = append(result, symbols...)
	}

	if len(result) == 0 {
		fmt.Fprint(os.Stderr, "must pass symbols as arguments or use --file or --all\n")
		os.Exit(1)
	}
	return result
}

// loadSymbolFile loads a newline delimited file of symbols from `filename` and returns them as a slice.
// Returns an error if any.
// Empty lines and rows starting with `#“ are ignored.
func loadSymbolFile(filename string) ([]string, error) {
	if filename == "" {
		return nil, fmt.Errorf("filename was empty")
	}

	fileBytes, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}

	var symbols []string
	scanner := bufio.NewScanner(bytes.NewReader(fileBytes))
	for scanner.Scan() {
		text := scanner.Text()
		if len(text) > 0 && text[0] != '#' { // skip empty lines and comments
			symbols = append(symbols, strings.TrimSpace(text))
		}
	}
	if err := scanner.Err(); err != nil {
		return symbols, err
	}
	return symbols, nil
}

///////////////////////////////////////////////////////////////////////////////

// resolveApiKey picks the Databento API key, as the MCP servers do: --key,
// then --key-file, then the file named by DATABENTO_API_KEY_FILE, then
// DATABENTO_API_KEY. A key read from a file is trimmed of surrounding space.
func resolveApiKey(key string, keyFile string, getenv func(string) string) (string, error) {
	if key != "" {
		return key, nil
	}
	if keyFile == "" {
		keyFile = getenv("DATABENTO_API_KEY_FILE")
	}
	if keyFile != "" {
		data, err := os.ReadFile(keyFile)
		if err != nil {
			return "", fmt.Errorf("failed to read key file: %w", err)
		}
		key = strings.TrimSpace(string(data))
		if key == "" {
			return "", fmt.Errorf("key file %s is empty", keyFile)
		}
		return key, nil
	}
	if key = getenv("DATABENTO_API_KEY"); key == "" {
		return "", fmt.Errorf("no Databento API key, use --key or --key-file or set the DATABENTO_API_KEY or DATABENTO_API_KEY_FILE envvar")
	}
	return key, nil
}

func requireDatabentoApiKey() string {
	key, err := resolveApiKey(databentoApiKey, databentoApiKeyFile, os.Getenv)
	requireNoError(err)
	databentoApiKey = key
	return key
}

func requireDateRange() dbn_hist.DateRange {
	var err error
	dateRange := dbn_hist.DateRange{}
	if startTimeArg != "" {
		dateRange.Start, err = iso8601.ParseString(startTimeArg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to parse --start as ISO 8601 time: %s\n", err.Error())
			os.Exit(1)
		}
	}
	if endTimeArg != "" {
		dateRange.End, err = iso8601.ParseString(endTimeArg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to parse --end as ISO 8601 time: %s\n", err.Error())
			os.Exit(1)
		}
	}
	return dateRange
}

func requireNoError(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", err.Error())
		os.Exit(1)
	}
}

func requireNoErrorMsg(err error, msg string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s %s\n", msg, err.Error())
		os.Exit(1)
	}
}

func requireHumanConfirmation(promptTitle string, verbName string) {
	doVerb := false
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewConfirm().
				Affirmative(fmt.Sprintf("Yes, %s", verbName)).
				Negative("No, Cancel").
				Title(promptTitle).
				Value(&doVerb),
		))
	err := form.Run()

	if err != nil {
		fmt.Fprintf(os.Stderr, "confirmation error: %s\n", err.Error())
		os.Exit(1)
	}
	if !doVerb {
		os.Exit(0)
	}
}

///////////////////////////////////////////////////////////////////////////////

func main() {
	addCommands()
	err := rootCmd.Execute()
	requireNoError(err)
}

// addCommands gives the root command its subcommands and flags. It is apart
// from main so that a test can have the whole command without running it.
func addCommands() {
	cobra.OnInitialize()

	rootCmd.PersistentFlags().StringVarP(&databentoApiKey, "key", "k", "", "Databento API key (or use DATABENTO_API_KEY envvar)")
	rootCmd.PersistentFlags().StringVar(&databentoApiKeyFile, "key-file", "", "File to read Databento API key from (or use DATABENTO_API_KEY_FILE envvar)")

	rootCmd.AddCommand(listDatasetsCmd)
	listDatasetsCmd.Flags().StringVarP(&startTimeArg, "start", "t", "", "Start time in ISO 8601 format")
	listDatasetsCmd.Flags().StringVarP(&endTimeArg, "end", "e", "", "End time in ISO 8601 format")
	listDatasetsCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")

	rootCmd.AddCommand(listPublishersCmd)
	listPublishersCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	listPublishersCmd.Flags().StringVarP(&outputFile, "parquet", "p", "", "Output PARQUET table to file ('-' is stdout)")

	rootCmd.AddCommand(listSchemasCmd)
	listSchemasCmd.Flags().StringVarP(&dataset, "dataset", "d", "", "Dataset to list schema for")
	listSchemasCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	listSchemasCmd.MarkFlagRequired("dataset")

	rootCmd.AddCommand(listFieldsCmd)
	listFieldsCmd.Flags().StringVarP(&schemaStr, "schema", "s", "", "Schema to list fields for")
	listFieldsCmd.Flags().VarP(&encoding, "encoding", "", "Encoding to use ('dbn', 'csv', 'json')")
	listFieldsCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	listFieldsCmd.MarkFlagRequired("schema")

	rootCmd.AddCommand(listUnitPricesCmd)
	listUnitPricesCmd.Flags().StringVarP(&dataset, "dataset", "d", "", "Dataset to list schema for")
	listUnitPricesCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	listUnitPricesCmd.MarkFlagRequired("dataset")

	rootCmd.AddCommand(getDatasetConditionCmd)
	getDatasetConditionCmd.Flags().StringVarP(&dataset, "dataset", "d", "", "Dataset to get condition for")
	getDatasetConditionCmd.Flags().StringVarP(&startTimeArg, "start", "t", "", "Start time in ISO 8601 format")
	getDatasetConditionCmd.Flags().StringVarP(&endTimeArg, "end", "e", "", "End time in ISO 8601 format")
	getDatasetConditionCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	getDatasetConditionCmd.MarkFlagRequired("dataset")

	rootCmd.AddCommand(getDatasetRangeCmd)
	getDatasetRangeCmd.Flags().StringVarP(&dataset, "dataset", "d", "", "Dataset to get date range for")
	getDatasetRangeCmd.MarkFlagRequired("dataset")

	rootCmd.AddCommand(getCostCmd)
	getCostCmd.Flags().StringVarP(&dataset, "dataset", "d", "", "Dataset to get cost for")
	getCostCmd.Flags().StringVarP(&schemaStr, "schema", "s", "", "Schema to get cost for")
	getCostCmd.Flags().StringVarP(&symbolsFile, "file", "f", "", "Newline delimited file to read symbols from (# is comment)")
	getCostCmd.Flags().BoolVarP(&allSymbols, "all", "", false, "Get record count for all symbols")
	getCostCmd.Flags().StringVarP(&startTimeArg, "start", "t", "", "Start time in ISO 8601 format")
	getCostCmd.Flags().StringVarP(&endTimeArg, "end", "e", "", "End time in ISO 8601 format")
	getCostCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	getCostCmd.Flags().VarP(&stypeIn, "sin", "", "Set stype_in: one of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default: 'raw')")
	getCostCmd.Flags().VarP(&stypeOut, "sout", "", "Set stype_out: one of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default: 'id')")
	getCostCmd.MarkFlagRequired("dataset")
	getCostCmd.MarkFlagRequired("schema")

	rootCmd.AddCommand(listJobsCmd)
	listJobsCmd.Flags().StringVarP(&stateFilter, "state", "", "", "Comma-separated Filter for job states. Can include 'received', 'queued', 'processing', 'done', and 'expired'.")
	listJobsCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	listJobsCmd.Flags().StringVarP(&startTimeArg, "start", "t", "", "Start time in ISO 8601 format (optional)")

	rootCmd.AddCommand(listFilesCmd)
	listFilesCmd.Flags().StringVarP(&jobID, "job", "", "", "Job ID to list files for")
	listFilesCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	listFilesCmd.MarkFlagRequired("job")

	rootCmd.AddCommand(downloadJobCmd)
	downloadJobCmd.Flags().StringVarP(&downloadOutputDir, "output-dir", "o", ".", "Directory to download into; files are written to <output-dir>/<job_id>/")
	downloadJobCmd.Flags().StringVarP(&downloadFilename, "filename", "f", "", "Download only this file of the job")
	downloadJobCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")

	rootCmd.AddCommand(submitJobCmd)
	submitJobCmd.Flags().StringVarP(&dataset, "dataset", "d", "", "Dataset to request")
	submitJobCmd.Flags().StringVarP(&schemaStr, "schema", "s", "", "Schema to request")
	submitJobCmd.Flags().VarP(&encoding, "encoding", "", "Encoding to use ('dbn', 'csv', 'json')")
	submitJobCmd.Flags().VarP(&compression, "compression", "", "Compression to use ('none', 'zstd')")
	submitJobCmd.Flags().StringVarP(&symbolsFile, "file", "f", "", "Newline delimited file to read symbols from (# is comment)")
	submitJobCmd.Flags().BoolVarP(&allSymbols, "all", "", false, "Request data for all symbols")
	submitJobCmd.Flags().BoolVarP(&useForce, "force", "", false, "Do not warn about all symbols or cost")
	submitJobCmd.Flags().StringVarP(&startTimeArg, "start", "t", "", "Start time in ISO 8601 format")
	submitJobCmd.Flags().StringVarP(&endTimeArg, "end", "e", "", "End time in ISO 8601 format")
	submitJobCmd.Flags().VarP(&stypeIn, "sin", "", "Set stype_in: one of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default: 'raw')")
	submitJobCmd.Flags().VarP(&stypeOut, "sout", "", "Set stype_out: one of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default: 'id')")
	submitJobCmd.MarkFlagRequired("dataset")
	submitJobCmd.MarkFlagRequired("schema")
	submitJobCmd.MarkFlagRequired("start")

	rootCmd.AddCommand(getRangeCmd)
	getRangeCmd.Flags().StringVarP(&dataset, "dataset", "d", "", "Dataset to request")
	getRangeCmd.Flags().StringVarP(&schemaStr, "schema", "s", "", "Schema to request")
	getRangeCmd.Flags().VarP(&encoding, "encoding", "", "Encoding to use ('dbn', 'csv', 'json')")
	getRangeCmd.Flags().VarP(&compression, "compression", "", "Compression to use ('none', 'zstd')")
	getRangeCmd.Flags().StringVarP(&symbolsFile, "file", "f", "", "Newline delimited file to read symbols from (# is comment)")
	getRangeCmd.Flags().BoolVarP(&allSymbols, "all", "", false, "Request data for all symbols")
	getRangeCmd.Flags().BoolVarP(&useForce, "force", "", false, "Do not warn about all symbols or cost")
	getRangeCmd.Flags().StringVarP(&startTimeArg, "start", "t", "", "Start time in ISO 8601 format")
	getRangeCmd.Flags().StringVarP(&endTimeArg, "end", "e", "", "End time in ISO 8601 format")
	getRangeCmd.Flags().VarP(&stypeIn, "sin", "", "Set stype_in: one of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default: 'raw')")
	getRangeCmd.Flags().VarP(&stypeOut, "sout", "", "Set stype_out: one of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default: 'id')")
	getRangeCmd.Flags().StringVarP(&outputFile, "output", "o", "", "Output file for data ('-' is stdout)")
	getRangeCmd.MarkFlagRequired("dataset")
	getRangeCmd.MarkFlagRequired("schema")
	getRangeCmd.MarkFlagRequired("start")
	getRangeCmd.MarkFlagRequired("output")

	rootCmd.AddCommand(resolveCmd)
	resolveCmd.Flags().StringVarP(&dataset, "dataset", "d", "", "Dataset to resolve")
	resolveCmd.Flags().StringVarP(&schemaStr, "schema", "s", "", "Schema to resolve")
	resolveCmd.Flags().BoolVarP(&allSymbols, "all", "", false, "Resolve all symbols")
	resolveCmd.Flags().StringVarP(&startTimeArg, "start", "t", "", "Start time in ISO 8601 format")
	resolveCmd.Flags().StringVarP(&endTimeArg, "end", "e", "", "End time in ISO 8601 format")
	resolveCmd.Flags().VarP(&stypeIn, "sin", "", "Set stype_in: one of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default: 'raw')")
	resolveCmd.Flags().VarP(&stypeOut, "sout", "", "Set stype_out: one of instrument_id, id, instr, raw_symbol, raw, smart, continuous, parent, nasdaq, cms (default: 'id')")
	resolveCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	resolveCmd.MarkFlagRequired("dataset")
	resolveCmd.MarkFlagRequired("start")

	rootCmd.AddCommand(tuiCmd)
	tuiCmd.Flags().IntVarP(&maxActiveDownloads, "limit", "l", defaultMaxActiveDownloads, "Limit maximum concurrent downloads")

	docsCmd.AddCommand(docsMarkdownCmd)
	docsCmd.AddCommand(docsManCmd)
	docsCmd.PersistentFlags().StringVarP(&docsOutputDir, "output", "o", "docs", "Output directory for generated docs")
	docsCmd.PersistentFlags().BoolVar(&docsEnableAutoGenTag, "enableAutoGenTag", false, "Enable auto-generation tag in docs")
	docsMarkdownCmd.Flags().BoolVar(&docsHugo, "hugo", false, "Generate Hugo-compatible markdown with YAML front matter")
	rootCmd.AddCommand(docsCmd)

	versionCmd.Flags().BoolVarP(&emitJSON, "json", "j", false, "Emit JSON instead of simple summary")
	rootCmd.AddCommand(versionCmd)
	rootCmd.SetVersionTemplate(version.String(rootCmd.Name()) + "\n")
}

///////////////////////////////////////////////////////////////////////////////

var rootCmd = &cobra.Command{
	Use:     "dbn-go-hist",
	Short:   "dbn-go-hist queries the Databento Historical API.",
	Long:    "dbn-go-hist queries the Databento Historical API.",
	Version: version.Get(),
}

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Prints version, revision, and build information",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		if emitJSON {
			printJSON(version.GetInfo(rootCmd.Name()))
			return
		}
		fmt.Fprintln(os.Stdout, version.String(rootCmd.Name()))
	},
}

var listDatasetsCmd = &cobra.Command{
	Use:     "datasets",
	Aliases: []string{"d"},
	Short:   "Queries Databento Hist for datasets and prints them",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		dateRange := requireDateRange()

		datasets, err := dbn_hist.ListDatasets(apiKey, dateRange)
		requireNoError(err)

		if emitJSON {
			printJSON(datasets)
			return
		}
		for _, dataset := range datasets {
			fmt.Fprintf(os.Stdout, "%s\n", dataset)
		}
	},
}

var listPublishersCmd = &cobra.Command{
	Use:     "publishers",
	Aliases: []string{"p"},
	Short:   "Queries Databento Hist for publishers and prints them",
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		publishers, err := dbn_hist.ListPublishers(apiKey)
		requireNoError(err)

		if emitJSON {
			printJSON(publishers)
			return
		}
		if outputFile != "" {
			err := dbn_file.WritePublishersAsParquet(publishers, false, outputFile)
			requireNoError(err)
			return
		}
		for _, publisher := range publishers {
			fmt.Fprintf(os.Stdout, "%d %s %s %s\n",
				publisher.PublisherID,
				publisher.Venue,
				publisher.Dataset,
				publisher.Description,
			)
		}
	},
}

var listSchemasCmd = &cobra.Command{
	Use:     "schemas",
	Aliases: []string{"s"},
	Short:   "Queries Databento Hist for publishers and prints them",
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		schemas, err := dbn_hist.ListSchemas(apiKey, dataset)
		requireNoError(err)

		if emitJSON {
			printJSON(schemas)
			return
		}
		for _, schema := range schemas {
			fmt.Fprintf(os.Stdout, "  %s\n", schema)
		}
	},
}

var listFieldsCmd = &cobra.Command{
	Use:     "fields",
	Aliases: []string{"f"},
	Short:   "Queries Databento Hist for fields of a schema/encoding and prints them",
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		schema, err := dbn.SchemaFromString(schemaStr)
		requireNoError(err)

		fields, err := dbn_hist.ListFields(apiKey, encoding, schema)
		requireNoError(err)

		if emitJSON {
			printJSON(fields)
			return
		}
		for _, field := range fields {
			fmt.Fprintf(os.Stdout, "%s %s\n", field.Name, field.TypeName)
		}
	},
}

var listUnitPricesCmd = &cobra.Command{
	Use:     "unit-prices",
	Aliases: []string{"u", "up"},
	Short:   "Queries Databento Hist for unit prices of a dataset",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		unitPrices, err := dbn_hist.ListUnitPrices(apiKey, dataset)
		requireNoError(err)

		if emitJSON {
			printJSON(unitPrices)
			return
		}
		for _, unitPrice := range unitPrices {
			fmt.Fprintf(os.Stdout, "%s %s\n", dataset, unitPrice.Mode)
			for schema, price := range unitPrice.UnitPrices {
				fmt.Fprintf(os.Stdout, "    %s  %0.4f\n", schema, price)
			}
		}
	},
}

var getDatasetConditionCmd = &cobra.Command{
	Use:     "dataset-condition",
	Aliases: []string{"dc"},
	Short:   "Queries Databento Hist for condition of a dataset",
	Args:    cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		conditions, err := dbn_hist.GetDatasetCondition(apiKey, dataset, requireDateRange())
		requireNoError(err)

		if emitJSON {
			printJSON(conditions)
			return
		}
		for _, c := range conditions {
			fmt.Fprintf(os.Stdout, "%s %s %s %s\n", dataset, c.Condition, c.Date, c.LastModified)
		}
	},
}

var getDatasetRangeCmd = &cobra.Command{
	Use:     "dataset-range",
	Aliases: []string{"dr"},
	Short:   "Queries Databento Hist for date range of a dataset",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		datasetRange, err := dbn_hist.GetDatasetRange(apiKey, dataset)
		requireNoError(err)

		fmt.Fprintf(os.Stdout, "%s start:%s end: %s\n",
			dataset,
			datasetRange.Start.Format(time.RFC3339),
			datasetRange.End.Format(time.RFC3339),
		)
	},
}

var getCostCmd = &cobra.Command{
	Use:     "cost",
	Aliases: []string{"c"},
	Short:   "Queries Databento Hist for the cost and size of a GetRange query",
	Args:    cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		symbols := requireSymbolArgs(args)
		metaParams := getMetadataQueryParams(symbols)

		cost, dataSize, recordCount, err := getCostsChunked(apiKey, symbols)
		requireNoError(err)

		if emitJSON {
			printJSON(map[string]interface{}{
				"dataset":      metaParams.Dataset,
				"schema":       metaParams.Schema,
				"num_symbols":  len(metaParams.Symbols),
				"query":        metaParams,
				"cost":         cost,
				"data_size":    dataSize,
				"record_count": recordCount,
			})
			return
		}
		fmt.Fprintf(os.Stdout, "%s  %s   $ %0.06f  %d bytes  %d records\n",
			metaParams.Dataset, metaParams.Schema, cost, dataSize, recordCount)
	},
}

var listJobsCmd = &cobra.Command{
	Use:     "jobs",
	Aliases: []string{"lj", "j"},
	Short:   "Lists Databento Hist jobs",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()

		// batch.list_jobs returns only each job's ID, state, and received time,
		// so the full descriptions are fetched one job at a time. A job whose
		// details could not be fetched is printed in its short form, and the
		// command then fails with the reason.
		jobs, detailsErr := dbn_hist.ListJobsWithDetails(apiKey, stateFilter, requireDateRange().Start)
		if len(jobs) == 0 {
			requireNoError(detailsErr)
		}

		if emitJSON {
			printJSON(jobs)
		} else {
			for _, job := range jobs {
				jstr, err := json.Marshal(job)
				requireNoError(err)
				fmt.Fprintf(os.Stdout, "%s\n", jstr)
			}
		}
		requireNoError(detailsErr)
	},
}

var listFilesCmd = &cobra.Command{
	Use:     "files",
	Aliases: []string{"lf", "f"},
	Short:   "Lists files for the given Databento Hist JobID",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()

		files, err := dbn_hist.ListFiles(apiKey, jobID)
		requireNoError(err)

		if emitJSON {
			printJSON(files)
			return
		}
		for _, file := range files {
			jstr, err := json.Marshal(file)
			requireNoError(err)
			fmt.Fprintf(os.Stdout, "%s\n", jstr)
		}
	},
}

var downloadJobCmd = &cobra.Command{
	Use:     "download-job <job_id>",
	Aliases: []string{"download", "dl"},
	Short:   "Downloads the files of a Databento Hist batch job",
	Long: `Downloads the files of a Databento Hist batch job into <output-dir>/<job_id>/.

All of the job's files are downloaded, or only the one named by --filename.
Each file's size and SHA-256 hash are checked against the job's file listing,
and a file is only written to its final path once it has been verified.
Files already present with the listed size and hash are not downloaded again.
The path of each file is printed on its own line, or as a JSON array with --json.`,
	Example: `  dbn-go-hist download-job GLBX-20240101-ABCDEF1234
  dbn-go-hist download-job GLBX-20240101-ABCDEF1234 -o ./data -f metadata.json`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()

		paths, err := dbn_hist.DownloadJob(apiKey, dbn_hist.DownloadJobParams{
			JobID:              args[0],
			OutputDir:          downloadOutputDir,
			FilenameToDownload: downloadFilename,
		})
		if emitJSON {
			if err == nil || len(paths) > 0 {
				printJSON(paths)
			}
			requireNoError(err)
			return
		}
		for _, path := range paths {
			fmt.Fprintf(os.Stdout, "%s\n", path)
		}
		requireNoError(err)
	},
}

var submitJobCmd = &cobra.Command{
	Use:     "submit-job",
	Aliases: []string{"submit"},
	Short:   "Submit a data request job to the Hist API",
	Args:    cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		symbols := requireSymbolArgs(args)
		jobParams := getSubmitJobParams(symbols)

		requireBudgetApproval(apiKey, symbols, &jobParams)

		batchJob, err := dbn_hist.SubmitJob(apiKey, jobParams)
		requireNoErrorMsg(err, "error submitting job")

		jstr, err := json.Marshal(batchJob)
		requireNoErrorMsg(err, "error unmarshalling batchJob")

		fmt.Fprintf(os.Stdout, "%s\n", jstr)
	},
}

var getRangeCmd = &cobra.Command{
	Use:     "get-range",
	Aliases: []string{"range"},
	Short:   "Download a range of data from the Hist API",
	Args:    cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		symbols := requireSymbolArgs(args)
		jobParams := getSubmitJobParams(symbols)

		requireBudgetApproval(apiKey, symbols, &jobParams)

		// The response is streamed to the output as it arrives, and an
		// output file is replaced only once the whole of it is there.
		err := downloadRange(outputFile, os.Stdout, func(w io.Writer) (int64, dbn_hist.ResponseInfo, error) {
			return dbn_hist.GetRangeToWriter(apiKey, jobParams, w)
		})
		requireNoErrorMsg(err, "error getting range:")
	},
}

var resolveCmd = &cobra.Command{
	Use:     "resolve",
	Aliases: []string{"symbols"},
	Short:   "Resolve symbols via the Databento Symbology API",
	Args:    cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		apiKey := requireDatabentoApiKey()
		symbols := requireSymbolArgs(args)
		dateRange := requireDateRange()

		resolveParams := dbn_hist.ResolveParams{
			Dataset:   dataset,
			Symbols:   symbols,
			StypeIn:   stypeIn,
			StypeOut:  stypeOut,
			DateRange: dateRange,
		}

		resolution, err := dbn_hist.SymbologyResolve(apiKey, resolveParams)
		requireNoError(err)

		if emitJSON {
			printJSON(resolution)
			return
		}

		// human mode just print the symbols
		for symbol := range resolution.Mappings {
			fmt.Fprintf(os.Stdout, "%s\n", symbol)
		}
	},
}

var tuiCmd = &cobra.Command{
	Use:     "tui",
	Aliases: []string{"symbols"},
	Short:   "dbn-go-hist TUI",
	Args:    cobra.ArbitraryArgs,
	Run: func(cmd *cobra.Command, args []string) {
		config := dbn_tui.Config{
			DatabentoApiKey:    requireDatabentoApiKey(),
			MaxActiveDownloads: maxActiveDownloads,
		}
		if config.MaxActiveDownloads < 0 {
			fmt.Fprintf(os.Stderr, "--limit cannot be negative\n")
			return
		}

		err := dbn_tui.Run(config)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s\n", err.Error())
		}
	},
}

//////////////////////////////////////////////////////////////////////////////

func requireBudgetApproval(apiKey string, symbols []string, params *dbn_hist.SubmitJobParams) {
	if useForce {
		return
	}

	if params.Symbols == "" || strings.Contains(params.Symbols, "ALL_SYMBOLS") {
		fmt.Fprint(os.Stderr, "Submitting for ALL_SYMBOLS...\n")
		requireHumanConfirmation(
			"Are you sure you want to submit for ALL_SYMBOLS?",
			"Submit for ALL")
	}

	// Request cost of this job
	fmt.Fprintf(os.Stderr, "Getting cost estimates for job...\n")
	cost, dataSize, recordCount, err := getCostsChunked(apiKey, symbols)
	requireNoError(err)

	fmt.Fprintf(os.Stderr, "Estimated cost of $%.2f for %s records and %s of data.\n",
		cost, humanize.Comma(int64(recordCount)), humanize.Bytes(uint64(dataSize)))
	requireHumanConfirmation("Are you sure you want to submit?\n", "Submit Job")
}

// printJSON is a generic helper to print a value as JSON to stdout.
func printJSON[T any](val T) {
	jstr, err := json.Marshal(val)
	requireNoError(err)
	_, err = fmt.Fprintf(os.Stdout, "%s\n", jstr)
	requireNoError(err)
}

// getCostsChunked returns the estimated costs and sizes for the given symbol list.
// Since it is a GET request, too many symbols in the request can result in
// a "414 Request-URI Too Large" error.  So we break it into smaller requests and sum the results.
func getCostsChunked(apiKey string, symbols []string) (totalCost float64, totalSize int, totalRecords int, err error) {
	// we break it into 200 symbol chunks
	const chunkSize = 200
	for i := 0; i < len(symbols); i += chunkSize {
		end := i + chunkSize
		if end > len(symbols) {
			end = len(symbols)
		}
		chunk := symbols[i:end]
		metaParams := getMetadataQueryParams(chunk)

		var cost float64
		var billableSize, recordCount int
		cost, err = dbn_hist.GetCost(apiKey, metaParams)
		if err != nil {
			return
		}
		totalCost += cost
		billableSize, err = dbn_hist.GetBillableSize(apiKey, metaParams)
		if err != nil {
			return
		}
		totalSize += billableSize
		recordCount, err = dbn_hist.GetRecordCount(apiKey, metaParams)
		if err != nil {
			return
		}
		totalRecords += recordCount
	}
	return
}
