package blobcli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/spf13/cobra"
)

type objectReference struct {
	App       string   `json:"app"`
	Namespace []string `json:"namespace"`
	Key       string   `json:"key"`
}

type statOutput struct {
	objectReference
	Size                      int64     `json:"size"`
	LastModified              time.Time `json:"last_modified"`
	Checksum                  string    `json:"checksum"`
	ChecksumAlgorithm         string    `json:"checksum_algorithm"`
	ContentType               string    `json:"content_type"`
	Filename                  string    `json:"filename"`
	TransferMetadataAvailable bool      `json:"transfer_metadata_available"`
}

func newListCommand(root *Root) *cobra.Command {
	var jsonOutput bool
	var nullOutput bool
	var rawOutput bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List flat blob keys in the selected scope",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if nullOutput && (jsonOutput || rawOutput) {
				return kflags.NewUsageErrorf("--null is mutually exclusive with --json and --raw")
			}
			return withStore(cmd.Context(), root.Source, root.client, func(store objectStore) error {
				encoder := json.NewEncoder(cmd.OutOrStdout())
				return store.List(cmd.Context(), func(desc blob.Descriptor) error {
					if jsonOutput {
						return encoder.Encode(reference(root.Source, desc.Key()))
					}
					key := desc.Key()
					if nullOutput {
						_, err := io.WriteString(cmd.OutOrStdout(), key+"\x00")
						return err
					}
					if !rawOutput {
						key = escapeKey(key)
					}
					_, err := fmt.Fprintln(cmd.OutOrStdout(), key)
					return err
				})
			})
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Write one JSON object per line")
	cmd.Flags().BoolVarP(&nullOutput, "null", "0", false, "Terminate raw keys with NUL")
	cmd.Flags().BoolVar(&rawOutput, "raw", false, "Disable backslash escaping")
	return cmd
}

func newStatCommand(root *Root) *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "stat <key>",
		Short: "Inspect blob metadata without reading payload bytes",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateBlobKey(args[0]); err != nil {
				return err
			}
			return withStore(cmd.Context(), root.Source, root.client, func(store objectStore) error {
				stat, metadata, available, err := store.Inspect(cmd.Context(), blob.Key(args[0]))
				if err != nil {
					return err
				}
				filename := ""
				if _, params, err := mime.ParseMediaType(metadata.Headers.Get("Content-Disposition")); err == nil {
					filename = params["filename"]
				}
				ref := reference(root.Source, args[0])
				out := statOutput{
					objectReference:           ref,
					Size:                      stat.Size,
					LastModified:              stat.LastModified.UTC(),
					Checksum:                  stat.Checksum,
					ChecksumAlgorithm:         stat.ChecksumAlgorithm,
					ContentType:               metadata.Headers.Get("Content-Type"),
					Filename:                  filename,
					TransferMetadataAvailable: available,
				}
				if jsonOutput {
					encoder := json.NewEncoder(cmd.OutOrStdout())
					encoder.SetIndent("", "  ")
					return encoder.Encode(out)
				}
				parts := append([]string{ref.App}, ref.Namespace...)
				parts = append(parts, ref.Key)
				_, err = fmt.Fprintf(
					cmd.OutOrStdout(),
					"%s\nsize: %d\nlast-modified: %s\nchecksum: %s\nchecksum-algorithm: %s\ncontent-type: %s\nfilename: %s\n",
					strings.Join(parts, "/"),
					out.Size,
					out.LastModified.UTC().Format(time.RFC3339Nano),
					out.Checksum,
					out.ChecksumAlgorithm,
					out.ContentType,
					out.Filename,
				)
				return err
			})
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Write JSON output")
	return cmd
}

func newGetCommand(root *Root) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "get <key>",
		Short: "Read a logical blob payload",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if output == "" {
				return kflags.NewUsageErrorf("must specify --output")
			}
			if err := validateBlobKey(args[0]); err != nil {
				return err
			}
			return withStore(cmd.Context(), root.Source, root.client, func(store objectStore) (retErr error) {
				reader, _, err := store.OpenReader(cmd.Context(), blob.Key(args[0]))
				if err != nil {
					return err
				}
				defer closeInto(&retErr, reader.Close)
				return writeOutput(cmd, output, func(dst io.Writer) error {
					_, err := copyContext(cmd.Context(), dst, reader)
					return err
				})
			})
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output path or - for stdout")
	return cmd
}

type putOptions struct {
	input        string
	size         int64
	contentType  string
	filename     string
	lastModified string
	force        bool
}

func newPutCommand(root *Root) *cobra.Command {
	options := putOptions{
		input:       "-",
		size:        unknownPayloadSize,
		contentType: "auto",
	}
	cmd := &cobra.Command{
		Use:   "put <key>",
		Short: "Write a logical blob payload",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPut(cmd, root, args[0], options)
		},
	}
	cmd.Flags().StringVarP(&options.input, "input", "i", options.input, "Input path or - for stdin")
	cmd.Flags().Int64Var(&options.size, "size", options.size, "Expected input size in bytes; required for unknown-length remote input")
	cmd.Flags().StringVar(&options.contentType, "content-type", options.contentType, "Content type, auto, or none")
	cmd.Flags().StringVar(&options.filename, "filename", options.filename, "Download filename")
	cmd.Flags().StringVar(&options.lastModified, "last-modified", options.lastModified, "RFC3339 last-modified time")
	cmd.Flags().BoolVarP(&options.force, "force", "f", false, "Replace an existing object")
	return cmd
}

func runPut(cmd *cobra.Command, root *Root, key string, options putOptions) (retErr error) {
	if err := validateBlobKey(key); err != nil {
		return err
	}
	if options.size < unknownPayloadSize {
		return kflags.NewUsageErrorf("--size must be non-negative")
	}
	modified := time.Now().UTC()
	if options.lastModified != "" {
		parsed, err := time.Parse(time.RFC3339, options.lastModified)
		if err != nil {
			return kflags.NewUsageErrorf("invalid --last-modified: %v", err)
		}
		modified = parsed.UTC()
	}

	input, closeInput, err := openInput(cmd, options.input)
	if err != nil {
		return err
	}
	defer closeInto(&retErr, closeInput)
	expectedSize := options.size
	if statter, ok := input.(interface{ Stat() (os.FileInfo, error) }); ok {
		if info, statErr := statter.Stat(); statErr == nil && info.Mode().IsRegular() {
			if expectedSize >= 0 && expectedSize != info.Size() {
				return kflags.NewUsageErrorf("--size=%d does not match input file size %d", expectedSize, info.Size())
			}
			expectedSize = info.Size()
		}
	}
	buffered := bufio.NewReader(input)
	var contentType string
	switch options.contentType {
	case "", "auto":
		peek, peekErr := buffered.Peek(512)
		if peekErr != nil && !errors.Is(peekErr, io.EOF) {
			return peekErr
		}
		if len(peek) == 0 && options.filename != "" {
			contentType = mime.TypeByExtension(filepath.Ext(options.filename))
		} else {
			contentType = http.DetectContentType(peek)
		}
	case "none":
	default:
		contentType = options.contentType
	}
	headers := http.Header{}
	if contentType != "" {
		headers.Set("Content-Type", contentType)
	}
	if options.filename != "" {
		headers.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
			"filename": options.filename,
		}))
	}
	metadata := blob.Metadata{Headers: headers}

	return withStore(cmd.Context(), root.Dest, root.client, func(store objectStore) error {
		desc := blob.Key(key)
		exists, err := objectExists(cmd.Context(), store, desc)
		if err != nil {
			return err
		}
		if exists && !options.force {
			return fmt.Errorf("destination object %q already exists; use --force to replace it", key)
		}
		_, err = store.Put(cmd.Context(), desc, buffered, metadata, modified, expectedSize)
		return err
	})
}

func newDeleteCommand(root *Root) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <key>",
		Short: "Delete one blob",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateBlobKey(args[0]); err != nil {
				return err
			}
			return withStore(cmd.Context(), root.Source, root.client, func(store objectStore) error {
				desc := blob.Key(args[0])
				exists, err := objectExists(cmd.Context(), store, desc)
				if err != nil {
					return err
				}
				if !exists {
					return fmt.Errorf("%w: blob %q", os.ErrNotExist, args[0])
				}
				return store.Delete(cmd.Context(), desc)
			})
		},
	}
}

func reference(flags *StoreFlags, key string) objectReference {
	return objectReference{
		App:       flags.App,
		Namespace: append([]string(nil), flags.Namespace...),
		Key:       key,
	}
}

func openInput(cmd *cobra.Command, path string) (io.Reader, func() error, error) {
	if path == "" || path == "-" {
		return cmd.InOrStdin(), func() error { return nil }, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return file, file.Close, nil
}

func writeOutput(cmd *cobra.Command, path string, write func(io.Writer) error) (retErr error) {
	if path == "-" {
		return write(cmd.OutOrStdout())
	}
	if path == "" {
		return kflags.NewUsageErrorf("output path is required")
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	remove := true
	closed := false
	defer func() {
		var closeErr error
		if !closed {
			closeErr = tmp.Close()
		}
		var removeErr error
		if remove {
			removeErr = os.Remove(tmpName)
			if errors.Is(removeErr, os.ErrNotExist) {
				removeErr = nil
			}
		}
		retErr = errors.Join(retErr, closeErr, removeErr)
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if err := write(tmp); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	closeErr := tmp.Close()
	closed = true
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	remove = false
	return nil
}

func copyContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buffer := make([]byte, 128*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := src.Read(buffer)
		if n > 0 {
			written, writeErr := dst.Write(buffer[:n])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
			if written != n {
				return total, io.ErrShortWrite
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return total, nil
			}
			return total, readErr
		}
	}
}

func digestPayload(ctx context.Context, src io.Reader) (int64, [sha256.Size]byte, error) {
	hasher := sha256.New()
	size, err := copyContext(ctx, hasher, src)
	var digest [sha256.Size]byte
	copy(digest[:], hasher.Sum(nil))
	return size, digest, err
}

func closeInto(result *error, close func() error) {
	*result = errors.Join(*result, close())
}

func objectExists(ctx context.Context, store objectStore, desc blob.Descriptor) (bool, error) {
	reader, _, err := store.OpenReader(ctx, desc)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, reader.Close()
}

func validateChoice(name, value string, allowed ...string) error {
	for _, candidate := range allowed {
		if value == candidate {
			return nil
		}
	}
	return kflags.NewUsageErrorf("invalid --%s=%s (want %s)", name, value, strings.Join(allowed, ", "))
}
