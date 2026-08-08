package blobcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/spf13/cobra"
)

const maxKeyRecordSize = 16 << 20

type copyOptions struct {
	input      string
	mapInput   string
	nullInput  bool
	rawInput   bool
	jobs       int
	compare    string
	results    string
	noProgress bool
}

type copyMapping struct {
	source      blob.Descriptor
	destination blob.Descriptor
}

type copyRecord struct {
	Source      objectReference `json:"source"`
	Destination objectReference `json:"destination"`
	Status      string          `json:"status"`
	Size        int64           `json:"size,omitempty"`
	Error       string          `json:"error,omitempty"`
}

type copySummary struct {
	statuses map[string]int64
	bytes    int64
}

func newCopyCommand(root *Root) *cobra.Command {
	options := copyOptions{
		jobs:    1,
		compare: "checksum",
		results: "none",
	}
	cmd := &cobra.Command{
		Use:   "copy [<source-key> [<destination-key>]]",
		Short: "Idempotently copy logical blobs without overwriting",
		Args:  cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCopy(cmd, root, args, options)
		},
	}
	cmd.Flags().StringVar(&options.input, "input", "", "Read identity key records from path or -")
	cmd.Flags().StringVar(&options.mapInput, "map-input", "", "Read source/destination mapping records from path or -")
	cmd.Flags().BoolVarP(&options.nullInput, "null", "0", false, "Read raw NUL-delimited fields")
	cmd.Flags().BoolVar(&options.rawInput, "raw", false, "Disable backslash decoding for text input")
	cmd.Flags().IntVar(&options.jobs, "jobs", options.jobs, "Maximum concurrent copies")
	cmd.Flags().StringVar(&options.compare, "compare", options.compare, "Existing object comparison: checksum, payload, metadata, or payload-metadata")
	cmd.Flags().StringVar(&options.results, "results", options.results, "Per-object output: none, text, or jsonl")
	cmd.Flags().BoolVar(&options.noProgress, "no-progress", false, "Disable progress output")
	return cmd
}

func runCopy(cmd *cobra.Command, root *Root, args []string, options copyOptions) (retErr error) {
	if options.jobs < 1 || options.jobs > 64 {
		return kflags.NewUsageErrorf("--jobs must be between 1 and 64")
	}
	if err := validateChoice("compare", options.compare, "checksum", "payload", "metadata", "payload-metadata"); err != nil {
		return err
	}
	if err := validateChoice("results", options.results, "none", "text", "jsonl"); err != nil {
		return err
	}
	if options.nullInput && options.rawInput {
		return kflags.NewUsageErrorf("--null and --raw are mutually exclusive")
	}
	inputs := 0
	if len(args) > 0 {
		inputs++
	}
	if options.input != "" {
		inputs++
	}
	if options.mapInput != "" {
		inputs++
	}
	if inputs != 1 {
		return kflags.NewUsageErrorf("specify positional keys, --input, or --map-input exactly once")
	}

	source, err := root.Source.open(cmd.Context(), root.client)
	if err != nil {
		return err
	}
	defer closeInto(&retErr, source.Close)
	destination, err := root.Dest.open(cmd.Context(), root.client)
	if err != nil {
		return err
	}
	defer closeInto(&retErr, destination.Close)
	log := logger.GetCtx(cmd.Context())
	log.Infof(
		"blob copy starting source=%s destination=%s jobs=%d compare=%s",
		storeLogName(root.Source),
		storeLogName(root.Dest),
		options.jobs,
		options.compare,
	)
	if options.compare == "metadata" {
		log.Warnf("blob copy metadata-only comparison does not compare payload bytes")
	}
	progress := newOperationProgress(cmd, "copy", options.noProgress)
	defer progress.Done()

	writer := &copyResultWriter{
		output: cmd.OutOrStdout(),
		mode:   options.results,
	}
	if options.results == "jsonl" {
		writer.json = json.NewEncoder(writer.output)
	}
	results, producerErr := parallelMap(
		cmd.Context(),
		options.jobs,
		func(emit func(copyMapping) error) error {
			return produceCopyMappings(cmd, args, options, emit)
		},
		func(mapping copyMapping) copyRecord {
			return copyOne(
				cmd.Context(),
				source,
				destination,
				root.Source,
				root.Dest,
				mapping,
				options.compare,
			)
		},
	)

	summary := copySummary{statuses: map[string]int64{}}
	var outputErr error
	lastProgressLog := time.Now()
	for result := range results {
		progress.Add(1)
		summary.statuses[result.Status]++
		if result.Status == "copied" {
			summary.bytes += result.Size
		}
		if outputErr == nil {
			outputErr = writer.Write(result)
		}
		if result.Status == "copied" || result.Status == "equal" {
			log.Debugf(
				"blob copy status=%s source=%q destination=%q",
				result.Status,
				result.Source.Key,
				result.Destination.Key,
			)
		} else {
			log.Warnf(
				"blob copy status=%s source=%q destination=%q",
				result.Status,
				result.Source.Key,
				result.Destination.Key,
			)
		}
		if time.Since(lastProgressLog) >= 30*time.Second {
			log.Infof(
				"blob copy progress copied=%d equal=%d failed=%d",
				summary.statuses["copied"],
				summary.statuses["equal"],
				copyFailureCount(summary.statuses),
			)
			lastProgressLog = time.Now()
		}
	}
	if err := <-producerErr; err != nil {
		return err
	}
	if outputErr != nil {
		return outputErr
	}
	failed := copyFailureCount(summary.statuses)
	log.Infof(
		"blob copy complete copied=%d equal=%d failed=%d bytes=%d",
		summary.statuses["copied"],
		summary.statuses["equal"],
		failed,
		summary.bytes,
	)
	if _, err := fmt.Fprintf(
		cmd.ErrOrStderr(),
		"copied=%d equal=%d failed=%d bytes=%d\n",
		summary.statuses["copied"],
		summary.statuses["equal"],
		failed,
		summary.bytes,
	); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d blob copy operation(s) failed", failed)
	}
	return nil
}

func copyFailureCount(statuses map[string]int64) int64 {
	var failed int64
	for status, count := range statuses {
		if status != "copied" && status != "equal" {
			failed += count
		}
	}
	return failed
}

func storeLogName(flags *StoreFlags) string {
	backend := flags.Flags.Backend
	if backend == "" {
		backend = "selfserve"
	}
	scope := append([]string{flags.App}, flags.Namespace...)
	return backend + ":" + strings.Join(scope, "/")
}

func produceCopyMappings(
	cmd *cobra.Command,
	args []string,
	options copyOptions,
	emit func(copyMapping) error,
) (retErr error) {
	if len(args) > 0 {
		destination := args[0]
		if len(args) == 2 {
			destination = args[1]
		}
		return emitValidatedMapping(args[0], destination, emit)
	}

	path := options.input
	mapped := false
	if options.mapInput != "" {
		path = options.mapInput
		mapped = true
	}
	input, closeInput, err := openInput(cmd, path)
	if err != nil {
		return err
	}
	defer closeInto(&retErr, closeInput)
	if options.nullInput {
		return readNULMappings(input, mapped, emit)
	}
	return readTextMappings(input, mapped, options.rawInput, emit)
}

func readTextMappings(input io.Reader, mapped, raw bool, emit func(copyMapping) error) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), maxKeyRecordSize)
	line := 0
	for scanner.Scan() {
		line++
		record := scanner.Text()
		var source, destination string
		if mapped {
			fields := strings.Split(record, "\t")
			if len(fields) != 2 {
				return fmt.Errorf("mapping input line %d must contain exactly two tab-separated fields", line)
			}
			source, destination = fields[0], fields[1]
		} else {
			source, destination = record, record
		}
		if !raw {
			var err error
			source, err = unescapeKey(source)
			if err != nil {
				return fmt.Errorf("decode source key on line %d: %w", line, err)
			}
			destination, err = unescapeKey(destination)
			if err != nil {
				return fmt.Errorf("decode destination key on line %d: %w", line, err)
			}
		}
		if err := emitValidatedMapping(source, destination, emit); err != nil {
			return fmt.Errorf("input line %d: %w", line, err)
		}
	}
	return scanner.Err()
}

func readNULMappings(input io.Reader, mapped bool, emit func(copyMapping) error) error {
	reader := bufio.NewReaderSize(input, 64*1024)
	record := 0
	for {
		source, err := readNULField(reader)
		if errors.Is(err, io.EOF) && source == "" {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read source field %d: %w", record+1, err)
		}
		destination := source
		if mapped {
			destination, err = readNULField(reader)
			if err != nil {
				return fmt.Errorf("read destination field %d: %w", record+1, err)
			}
		}
		record++
		if err := emitValidatedMapping(source, destination, emit); err != nil {
			return fmt.Errorf("input record %d: %w", record, err)
		}
	}
}

func readNULField(reader *bufio.Reader) (string, error) {
	data := make([]byte, 0, 64*1024)
	for {
		fragment, err := reader.ReadSlice(0)
		if len(data)+len(fragment) > maxKeyRecordSize {
			return "", fmt.Errorf("key field exceeds %d bytes", maxKeyRecordSize)
		}
		data = append(data, fragment...)
		switch {
		case err == nil:
			return string(data[:len(data)-1]), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(data) == 0:
			return "", io.EOF
		case errors.Is(err, io.EOF):
			return "", fmt.Errorf("unterminated NUL-delimited field")
		default:
			return "", err
		}
	}
}

func emitValidatedMapping(source, destination string, emit func(copyMapping) error) error {
	if err := validateBlobKey(source); err != nil {
		return fmt.Errorf("invalid source key: %w", err)
	}
	if err := validateBlobKey(destination); err != nil {
		return fmt.Errorf("invalid destination key: %w", err)
	}
	return emit(copyMapping{source: blob.Key(source), destination: blob.Key(destination)})
}

func copyOne(
	ctx context.Context,
	source, destination objectStore,
	sourceFlags, destinationFlags *StoreFlags,
	mapping copyMapping,
	compare string,
) (result copyRecord) {
	result = copyRecord{
		Source:      reference(sourceFlags, mapping.source.Key()),
		Destination: reference(destinationFlags, mapping.destination.Key()),
		Status:      "failed",
	}
	if err := ctx.Err(); err != nil {
		result.Status = "cancelled"
		result.Error = boundedError(err)
		return result
	}

	destinationReader, destinationState, err := destination.OpenReader(ctx, mapping.destination)
	if err == nil {
		sourceReader, sourceState, sourceErr := source.OpenReader(ctx, mapping.source)
		if sourceErr != nil {
			_ = destinationReader.Close()
			if errors.Is(sourceErr, os.ErrNotExist) {
				result.Status = "source_missing"
			}
			result.Error = boundedError(sourceErr)
			return result
		}
		equal, compareErr := compareExisting(
			ctx,
			source,
			destination,
			mapping,
			sourceReader,
			destinationReader,
			sourceState,
			destinationState,
			compare,
		)
		if compareErr != nil {
			result.Status = "comparison_failed"
			result.Error = boundedError(compareErr)
			return result
		}
		if equal {
			result.Status = "equal"
			return result
		}
		result.Status = "destination_conflict"
		result.Error = "existing destination differs from source"
		return result
	}
	if !errors.Is(err, os.ErrNotExist) {
		result.Error = boundedError(err)
		return result
	}

	sourceReader, sourceState, err := source.OpenReader(ctx, mapping.source)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			result.Status = "source_missing"
		}
		result.Error = boundedError(err)
		return result
	}
	defer func() {
		if sourceReader != nil {
			closeErr := sourceReader.Close()
			if closeErr != nil {
				if result.Error == "" {
					result.Error = boundedError(closeErr)
				} else {
					result.Error = boundedError(errors.Join(errors.New(result.Error), closeErr))
				}
			}
		}
	}()
	modified := sourceState.Stat.LastModified
	if modified.IsZero() {
		modified = time.Now().UTC()
	}
	written, putErr := destination.Put(
		ctx,
		mapping.destination,
		sourceReader,
		sourceState.Metadata,
		modified,
		sourceState.Stat.Size,
	)
	closeErr := sourceReader.Close()
	sourceReader = nil
	if err := errors.Join(putErr, closeErr); err != nil {
		if errors.Is(err, context.Canceled) {
			result.Status = "cancelled"
		}
		result.Error = boundedError(err)
		return result
	}
	result.Status = "copied"
	result.Size = written
	return result
}

func compareExisting(
	ctx context.Context,
	source, destination objectStore,
	mapping copyMapping,
	sourceReader, destinationReader io.ReadCloser,
	sourceState, destinationState storedMetadata,
	mode string,
) (bool, error) {
	closeReaders := func(err error) error {
		return errors.Join(err, sourceReader.Close(), destinationReader.Close())
	}
	compareMetadata := mode == "metadata" || mode == "payload-metadata"
	if compareMetadata {
		if !sourceState.MetadataAvailable || !destinationState.MetadataAvailable {
			return false, closeReaders(fmt.Errorf("transferable metadata is unavailable"))
		}
		if !equalStoredMetadata(sourceState, destinationState) {
			return false, closeReaders(nil)
		}
	}
	if mode == "metadata" {
		return true, closeReaders(nil)
	}

	if mode == "checksum" {
		sourceStat, _, _, sourceErr := source.Inspect(ctx, mapping.source)
		destinationStat, _, _, destinationErr := destination.Inspect(ctx, mapping.destination)
		sourceAlgorithm := normalizeChecksumAlgorithm(sourceStat.ChecksumAlgorithm)
		destinationAlgorithm := normalizeChecksumAlgorithm(destinationStat.ChecksumAlgorithm)
		if sourceErr == nil && destinationErr == nil &&
			sourceStat.Size >= 0 && destinationStat.Size >= 0 &&
			sourceStat.Checksum != "" && destinationStat.Checksum != "" &&
			sourceAlgorithm != "" && destinationAlgorithm != "" &&
			sourceAlgorithm == destinationAlgorithm {
			equal := sourceStat.Size == destinationStat.Size &&
				sourceStat.Checksum == destinationStat.Checksum
			return equal, closeReaders(nil)
		}
	}

	leftSize, leftDigest, leftErr := digestPayload(ctx, sourceReader)
	rightSize, rightDigest, rightErr := digestPayload(ctx, destinationReader)
	if err := closeReaders(errors.Join(leftErr, rightErr)); err != nil {
		return false, err
	}
	return leftSize == rightSize && leftDigest == rightDigest, nil
}

func equalStoredMetadata(left, right storedMetadata) bool {
	leftHeaders := left.Metadata.Headers
	rightHeaders := right.Metadata.Headers
	if len(leftHeaders) != len(rightHeaders) {
		return false
	}
	for name, values := range leftHeaders {
		if comparableHeaderValue(name, values) != comparableHeaderValue(name, rightHeaders.Values(name)) {
			return false
		}
	}
	if left.LastModifiedTransferable && right.LastModifiedTransferable {
		return left.Stat.LastModified.UTC().Equal(right.Stat.LastModified.UTC())
	}
	return true
}

func comparableHeaderValue(name string, values []string) string {
	value := strings.Join(values, ",")
	if !strings.EqualFold(name, "Content-Disposition") {
		return value
	}
	disposition, params, err := mime.ParseMediaType(value)
	if err != nil {
		return value
	}
	return mime.FormatMediaType(disposition, params)
}

type copyResultWriter struct {
	output io.Writer
	mode   string
	json   *json.Encoder
}

func (w *copyResultWriter) Write(record copyRecord) error {
	switch w.mode {
	case "none":
		return nil
	case "jsonl":
		return w.json.Encode(record)
	case "text":
		_, err := fmt.Fprintf(
			w.output,
			"%s\t%s\t%s\t%s\n",
			record.Status,
			escapeKey(record.Source.Key),
			escapeKey(record.Destination.Key),
			escapeKey(record.Error),
		)
		return err
	default:
		return fmt.Errorf("unknown result mode %q", w.mode)
	}
}

func escapeKey(value string) string {
	var out strings.Builder
	for _, ch := range []byte(value) {
		switch ch {
		case '\\':
			out.WriteString(`\\`)
		case '\t':
			out.WriteString(`\t`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		default:
			if ch < 0x20 || ch == 0x7f {
				fmt.Fprintf(&out, `\x%02x`, ch)
			} else {
				out.WriteByte(ch)
			}
		}
	}
	return out.String()
}

func unescapeKey(value string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] != '\\' {
			out.WriteByte(value[i])
			continue
		}
		i++
		if i >= len(value) {
			return "", fmt.Errorf("trailing backslash")
		}
		switch value[i] {
		case '\\':
			out.WriteByte('\\')
		case 't':
			out.WriteByte('\t')
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 'x':
			if i+2 >= len(value) {
				return "", fmt.Errorf("short hexadecimal escape")
			}
			decoded, err := strconv.ParseUint(value[i+1:i+3], 16, 8)
			if err != nil {
				return "", fmt.Errorf("invalid hexadecimal escape: %w", err)
			}
			out.WriteByte(byte(decoded))
			i += 2
		default:
			return "", fmt.Errorf("unknown escape \\%c", value[i])
		}
	}
	return out.String(), nil
}
