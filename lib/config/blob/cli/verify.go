package blobcli

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/crc64"
	"os"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/config/blob"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/spf13/cobra"
)

const crc64NVMEPolynomial = 0x9a6c9329ac4bc9b5

type verifyRecord struct {
	objectReference
	Status            string `json:"status"`
	Size              int64  `json:"size,omitempty"`
	Checksum          string `json:"checksum,omitempty"`
	ChecksumAlgorithm string `json:"checksum_algorithm,omitempty"`
	Error             string `json:"error,omitempty"`
}

func newVerifyCommand(root *Root) *cobra.Command {
	var jobs int
	var resultsOutput string
	var noProgress bool
	cmd := &cobra.Command{
		Use:   "verify [key]",
		Short: "Verify blob payloads against backend metadata",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if jobs < 1 || jobs > 64 {
				return kflags.NewUsageErrorf("--jobs must be between 1 and 64")
			}
			if err := validateChoice("results", resultsOutput, "none", "text", "jsonl"); err != nil {
				return err
			}
			return withStore(cmd.Context(), root.Source, root.client, func(store objectStore) error {
				log := logger.GetCtx(cmd.Context())
				log.Infof("blob verify starting source=%s jobs=%d", storeLogName(root.Source), jobs)
				progress := newOperationProgress(cmd, "verify", noProgress)
				defer progress.Done()
				results, producerErr := parallelMap(
					cmd.Context(),
					jobs,
					func(emit func(blob.Descriptor) error) error {
						if len(args) == 1 {
							if err := validateBlobKey(args[0]); err != nil {
								return err
							}
							return emit(blob.Key(args[0]))
						}
						return store.List(cmd.Context(), emit)
					},
					func(desc blob.Descriptor) verifyRecord {
						return verifyObject(cmd.Context(), store, root.Source, desc)
					},
				)

				encoder := json.NewEncoder(cmd.OutOrStdout())
				verified, failures := 0, 0
				var outputErr error
				lastProgressLog := time.Now()
				for record := range results {
					progress.Add(1)
					if record.Status == "verified" {
						verified++
						log.Debugf("blob verify status=verified key=%q", record.Key)
					} else {
						failures++
						log.Warnf("blob verify status=%s key=%q", record.Status, record.Key)
					}
					if time.Since(lastProgressLog) >= 30*time.Second {
						log.Infof("blob verify progress verified=%d failed=%d", verified, failures)
						lastProgressLog = time.Now()
					}
					if outputErr != nil {
						continue
					}
					switch resultsOutput {
					case "none":
						continue
					case "jsonl":
						outputErr = encoder.Encode(record)
					case "text":
						_, outputErr = fmt.Fprintf(
							cmd.OutOrStdout(),
							"%s\t%s\t%s\n",
							record.Status,
							escapeKey(record.Key),
							escapeKey(record.Error),
						)
					}
				}
				if err := <-producerErr; err != nil {
					return err
				}
				if outputErr != nil {
					return outputErr
				}
				log.Infof("blob verify complete verified=%d failed=%d", verified, failures)
				if _, err := fmt.Fprintf(
					cmd.ErrOrStderr(),
					"verified=%d failed=%d\n",
					verified,
					failures,
				); err != nil {
					return err
				}
				if failures > 0 {
					return fmt.Errorf("%d blob verification(s) failed", failures)
				}
				return nil
			})
		},
	}
	cmd.Flags().IntVar(&jobs, "jobs", 1, "Maximum concurrent verifications")
	cmd.Flags().StringVar(&resultsOutput, "results", "none", "Per-object output: none, text, or jsonl")
	cmd.Flags().BoolVar(&noProgress, "no-progress", false, "Disable progress output")
	return cmd
}

func verifyObject(ctx context.Context, store objectStore, flags *StoreFlags, desc blob.Descriptor) verifyRecord {
	record := verifyRecord{
		objectReference: reference(flags, desc.Key()),
		Status:          "metadata_error",
	}
	if err := validateBlobKey(desc.Key()); err != nil {
		record.Error = boundedError(err)
		return record
	}
	stat, _, _, err := store.Inspect(ctx, desc)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			record.Status = "missing"
		}
		record.Error = boundedError(err)
		return record
	}
	record.Size = stat.Size
	record.Checksum = stat.Checksum
	record.ChecksumAlgorithm = stat.ChecksumAlgorithm
	if stat.Checksum == "" || stat.ChecksumAlgorithm == "" {
		record.Error = "backend stat has no checksum"
		return record
	}
	hasher, encode, err := checksumHasher(stat.ChecksumAlgorithm)
	if err != nil {
		record.Error = boundedError(err)
		return record
	}
	reader, _, err := store.OpenReader(ctx, desc)
	if err != nil {
		record.Status = "read_error"
		record.Error = boundedError(err)
		return record
	}
	size, readErr := copyContext(ctx, hasher, reader)
	closeErr := reader.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		record.Status = "read_error"
		record.Error = boundedError(err)
		return record
	}
	if size != stat.Size {
		record.Status = "size_mismatch"
		record.Error = fmt.Sprintf("read %d bytes, metadata declares %d", size, stat.Size)
		return record
	}
	actual := encode(hasher.Sum(nil))
	if actual != stat.Checksum {
		record.Status = "checksum_mismatch"
		record.Error = fmt.Sprintf("computed %s, metadata declares %s", actual, stat.Checksum)
		return record
	}
	record.Status = "verified"
	return record
}

func checksumHasher(algorithm string) (hash.Hash, func([]byte) string, error) {
	switch normalizeChecksumAlgorithm(algorithm) {
	case "sha256":
		return sha256.New(), base64.StdEncoding.EncodeToString, nil
	case "crc64nvme":
		return crc64.New(crc64.MakeTable(crc64NVMEPolynomial)), base64.StdEncoding.EncodeToString, nil
	default:
		return nil, nil, fmt.Errorf("unsupported checksum algorithm %q", algorithm)
	}
}

func normalizeChecksumAlgorithm(algorithm string) string {
	normalized := strings.ToLower(strings.TrimSpace(algorithm))
	normalized = strings.ReplaceAll(normalized, "-", "")
	normalized = strings.ReplaceAll(normalized, "_", "")
	return normalized
}

func boundedError(err error) string {
	if err == nil {
		return ""
	}
	const limit = 1024
	message := err.Error()
	if len(message) <= limit {
		return message
	}
	return message[:limit]
}
