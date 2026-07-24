package blobcli

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
	blobfactory "github.com/ccontavalli/enkit/lib/config/blob/factory"
	"github.com/ccontavalli/enkit/lib/config/directory"
	"github.com/ccontavalli/enkit/lib/kflags"
	"github.com/ccontavalli/enkit/lib/logger"
	"github.com/spf13/cobra"
)

type archiveFormat struct {
	Type      string    `json:"type"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	App       string    `json:"app"`
	Namespace []string  `json:"namespace"`
}

type archiveObject struct {
	Sequence          int64     `json:"sequence"`
	Key               string    `json:"key"`
	Size              int64     `json:"size"`
	Checksum          string    `json:"checksum,omitempty"`
	ChecksumAlgorithm string    `json:"checksum_algorithm,omitempty"`
	LastModified      time.Time `json:"last_modified"`
	ContentType       string    `json:"content_type,omitempty"`
	Filename          string    `json:"filename,omitempty"`
}

type archiveSummary struct {
	ObjectCount       int64 `json:"object_count"`
	TotalLogicalBytes int64 `json:"total_logical_bytes"`
}

func newBackupCommand(root *Root) *cobra.Command {
	var output string
	var noProgress bool
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Back up logical blobs to a streamable tar archive",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output == "" {
				return kflags.NewUsageErrorf("must specify --output")
			}
			if err := validateBackupOutput(root.Source, output); err != nil {
				return err
			}
			return withStore(cmd.Context(), root.Source, root.client, func(store objectStore) error {
				log := logger.GetCtx(cmd.Context())
				log.Infof("blob backup starting source=%s", storeLogName(root.Source))
				progress := newOperationProgress(cmd, "backup", noProgress)
				defer progress.Done()
				var progressObjects, progressBytes int64
				lastProgressLog := time.Now()
				if err := writeOutput(cmd, output, func(dst io.Writer) error {
					return writeBackup(cmd.Context(), dst, store, root.Source, func(size int64) {
						progress.Add(1)
						progressObjects++
						progressBytes += size
						if time.Since(lastProgressLog) >= 30*time.Second {
							log.Infof(
								"blob backup progress source=%s objects=%d bytes=%d",
								storeLogName(root.Source),
								progressObjects,
								progressBytes,
							)
							lastProgressLog = time.Now()
						}
					})
				}); err != nil {
					log.Warnf("blob backup failed source=%s", storeLogName(root.Source))
					return err
				}
				log.Infof(
					"blob backup complete source=%s objects=%d bytes=%d",
					storeLogName(root.Source),
					progressObjects,
					progressBytes,
				)
				_, err := fmt.Fprintf(
					cmd.ErrOrStderr(),
					"backed-up=%d bytes=%d\n",
					progressObjects,
					progressBytes,
				)
				return err
			})
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output archive path or - for stdout")
	cmd.Flags().BoolVar(&noProgress, "no-progress", false, "Disable progress output")
	return cmd
}

func validateBackupOutput(flags *StoreFlags, output string) error {
	if output == "" || output == "-" ||
		flags.Flags.Backend == blobfactory.BackendS3 ||
		flags.Flags.SelfServe == nil ||
		flags.Flags.SelfServe.StreamStore == nil ||
		!strings.Contains(flags.Flags.SelfServe.StreamStore.StoreType, "directory") {
		return nil
	}
	storeFlags := flags.Flags.SelfServe.StreamStore
	if storeFlags.Directory == nil {
		return nil
	}
	var scope string
	if storeFlags.Directory.Path == "" {
		var err error
		scope, err = directory.GetConfigDir(flags.App, flags.Namespace...)
		if err != nil {
			return err
		}
	} else {
		components, err := config.EncodeScope(config.DefaultKeyCodec(), flags.App, flags.Namespace...)
		if err != nil {
			return err
		}
		scope = filepath.Join(append([]string{storeFlags.Directory.Path}, components...)...)
	}
	root, err := filepath.Abs(scope)
	if err != nil {
		return err
	}
	candidate, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
		root = resolved
	}
	if resolved, resolveErr := filepath.EvalSymlinks(filepath.Dir(candidate)); resolveErr == nil {
		candidate = filepath.Join(resolved, filepath.Base(candidate))
	}
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		return err
	}
	if relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))) {
		return kflags.NewUsageErrorf(
			"backup output %q is inside the selected source scope; use --output=- or a path outside %q",
			output,
			scope,
		)
	}
	return nil
}

func writeBackup(
	ctx context.Context,
	output io.Writer,
	store objectStore,
	flags *StoreFlags,
	onObject func(int64),
) (retErr error) {
	tw := tar.NewWriter(output)
	tarClosed := false
	defer func() {
		if !tarClosed {
			retErr = errors.Join(retErr, tw.Close())
		}
	}()
	format := archiveFormat{
		Type:      "enkit_blob_backup",
		Version:   1,
		CreatedAt: time.Now().UTC(),
		App:       flags.App,
		Namespace: append([]string(nil), flags.Namespace...),
	}
	if err := writeTarJSON(tw, "format.json", format); err != nil {
		return err
	}
	var count, total int64
	if err := store.List(ctx, func(desc blob.Descriptor) error {
		if err := validateBlobKey(desc.Key()); err != nil {
			return err
		}
		stat, _, _, statErr := store.Inspect(ctx, desc)
		if statErr != nil && !errors.Is(statErr, blob.ErrMetadataUnsupported) {
			return statErr
		}
		reader, state, err := store.OpenReader(ctx, desc)
		if err != nil {
			return err
		}
		if statErr == nil {
			if state.Stat.Size >= 0 && stat.Size >= 0 && state.Stat.Size != stat.Size {
				return errors.Join(
					fmt.Errorf("source %q reports inconsistent sizes", desc.Key()),
					reader.Close(),
				)
			}
			if stat.Size >= 0 {
				state.Stat.Size = stat.Size
			}
			if state.Stat.LastModified.IsZero() {
				state.Stat.LastModified = stat.LastModified
			}
			state.Stat.Checksum = stat.Checksum
			state.Stat.ChecksumAlgorithm = stat.ChecksumAlgorithm
		}
		if state.Stat.Size < 0 {
			return errors.Join(
				fmt.Errorf("source %q does not report its logical size; tar backup cannot stream an unknown-size object", desc.Key()),
				reader.Close(),
			)
		}
		if state.Stat.Checksum == "" || state.Stat.ChecksumAlgorithm == "" {
			state.Stat.Checksum = ""
			state.Stat.ChecksumAlgorithm = ""
		}

		modified := state.Stat.LastModified
		if modified.IsZero() {
			modified = format.CreatedAt
		}
		record := archiveObject{
			Sequence:          count + 1,
			Key:               desc.Key(),
			Size:              state.Stat.Size,
			Checksum:          state.Stat.Checksum,
			ChecksumAlgorithm: state.Stat.ChecksumAlgorithm,
			LastModified:      modified.UTC(),
			ContentType:       state.Metadata.ContentType,
			Filename:          state.Metadata.Filename,
		}
		base := fmt.Sprintf("objects/%012d", record.Sequence)
		if err := writeTarJSON(tw, base+".json", record); err != nil {
			return errors.Join(err, reader.Close())
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:     base + ".data",
			Mode:     0o600,
			Size:     record.Size,
			ModTime:  record.LastModified,
			Typeflag: tar.TypeReg,
		}); err != nil {
			return errors.Join(err, reader.Close())
		}
		exact := &exactSizeReader{source: reader, expected: record.Size, remaining: record.Size}
		size, copyErr := copyContext(ctx, tw, exact)
		if err := errors.Join(copyErr, reader.Close()); err != nil {
			return err
		}
		count++
		total += size
		if onObject != nil {
			onObject(size)
		}
		return nil
	}); err != nil {
		return err
	}
	summary := archiveSummary{
		ObjectCount:       count,
		TotalLogicalBytes: total,
	}
	if err := writeTarJSON(tw, "summary.json", summary); err != nil {
		return err
	}
	retErr = tw.Close()
	tarClosed = true
	return retErr
}

func newRestoreCommand(root *Root) *cobra.Command {
	var input string
	var compare string
	var noProgress bool
	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Restore logical blobs from an enstore tar archive",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			if err := validateChoice("compare", compare, "checksum", "payload", "metadata", "payload-metadata"); err != nil {
				return err
			}
			reader, closeInput, err := openInput(cmd, input)
			if err != nil {
				return err
			}
			defer closeInto(&retErr, closeInput)
			return withStore(cmd.Context(), root.Dest, root.client, func(store objectStore) error {
				log := logger.GetCtx(cmd.Context())
				log.Infof(
					"blob restore starting destination=%s compare=%s",
					storeLogName(root.Dest),
					compare,
				)
				if compare == "metadata" {
					log.Warnf("blob restore metadata-only comparison does not compare payload bytes")
				}
				progress := newOperationProgress(cmd, "restore", noProgress)
				defer progress.Done()
				var progressObjects, progressBytes int64
				lastProgressLog := time.Now()
				if err := restoreArchive(
					cmd.Context(),
					reader,
					store,
					compare,
					func(size int64) {
						progress.Add(1)
						progressObjects++
						progressBytes += size
						if time.Since(lastProgressLog) >= 30*time.Second {
							log.Infof(
								"blob restore progress destination=%s objects=%d bytes=%d",
								storeLogName(root.Dest),
								progressObjects,
								progressBytes,
							)
							lastProgressLog = time.Now()
						}
					},
				); err != nil {
					log.Warnf("blob restore failed destination=%s", storeLogName(root.Dest))
					return err
				}
				log.Infof(
					"blob restore complete destination=%s objects=%d bytes=%d",
					storeLogName(root.Dest),
					progressObjects,
					progressBytes,
				)
				_, err := fmt.Fprintf(
					cmd.ErrOrStderr(),
					"restored=%d bytes=%d\n",
					progressObjects,
					progressBytes,
				)
				return err
			})
		},
	}
	cmd.Flags().StringVarP(&input, "input", "i", "-", "Input archive path or - for stdin")
	cmd.Flags().StringVar(&compare, "compare", "checksum", "Existing object comparison: checksum, payload, metadata, or payload-metadata")
	cmd.Flags().BoolVar(&noProgress, "no-progress", false, "Disable progress output")
	return cmd
}

func restoreArchive(
	ctx context.Context,
	input io.Reader,
	store objectStore,
	compare string,
	onObject func(int64),
) error {
	tr := tar.NewReader(bufio.NewReader(input))
	header, err := tr.Next()
	if err != nil {
		return err
	}
	if header.Name != "format.json" {
		return fmt.Errorf("archive must start with format.json")
	}
	if header.Typeflag != tar.TypeReg {
		return fmt.Errorf("format.json must be a regular file")
	}
	var format archiveFormat
	if err := decodeTarJSON(tr, header.Size, &format); err != nil {
		return err
	}
	if format.Type != "enkit_blob_backup" || format.Version != 1 {
		return fmt.Errorf("unsupported blob backup format")
	}
	if err := validateBlobScope(format.App, format.Namespace); err != nil {
		return fmt.Errorf("invalid archived source scope: %w", err)
	}

	var count, total int64
	for {
		header, err = tr.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return fmt.Errorf("archive is missing summary.json")
			}
			return err
		}
		if header.Name == "summary.json" {
			if header.Typeflag != tar.TypeReg {
				return fmt.Errorf("summary.json must be a regular file")
			}
			var summary archiveSummary
			if err := decodeTarJSON(tr, header.Size, &summary); err != nil {
				return err
			}
			if summary.ObjectCount != count || summary.TotalLogicalBytes != total {
				return fmt.Errorf("archive summary does not match restored objects")
			}
			if _, err := tr.Next(); !errors.Is(err, io.EOF) {
				if err == nil {
					return fmt.Errorf("archive contains members after summary.json")
				}
				return err
			}
			return nil
		}
		if !strings.HasSuffix(header.Name, ".json") || !strings.HasPrefix(header.Name, "objects/") {
			return fmt.Errorf("unexpected archive member %q", header.Name)
		}
		if header.Typeflag != tar.TypeReg {
			return fmt.Errorf("archive metadata member %q must be a regular file", header.Name)
		}
		var record archiveObject
		if err := decodeTarJSON(tr, header.Size, &record); err != nil {
			return err
		}
		expectedSequence := count + 1
		expectedMetadataName := fmt.Sprintf("objects/%012d.json", expectedSequence)
		if record.Sequence != expectedSequence || header.Name != expectedMetadataName {
			return fmt.Errorf(
				"archive object sequence %d must use member %q",
				expectedSequence,
				expectedMetadataName,
			)
		}
		if err := validateBlobKey(record.Key); err != nil {
			return err
		}
		dataHeader, err := tr.Next()
		if err != nil {
			return err
		}
		expectedDataName := strings.TrimSuffix(header.Name, ".json") + ".data"
		if dataHeader.Name != expectedDataName {
			return fmt.Errorf("metadata %q must be followed by %q", header.Name, expectedDataName)
		}
		if dataHeader.Typeflag != tar.TypeReg {
			return fmt.Errorf("archive data member %q must be a regular file", dataHeader.Name)
		}
		if dataHeader.Size != record.Size {
			return fmt.Errorf("archive object %q tar size does not match metadata", record.Key)
		}
		if record.Size < 0 {
			return fmt.Errorf("archive object %q has an invalid payload size", record.Key)
		}
		payloadSource := io.Reader(tr)
		var validatePayload func() error
		if (record.Checksum == "") != (record.ChecksumAlgorithm == "") {
			return fmt.Errorf("archive object %q has incomplete backend checksum metadata", record.Key)
		} else if record.Checksum != "" {
			// Preserve the source backend's checksum as opaque metadata. Validate
			// algorithms known here, but never pass it to the destination backend.
			payloadHash, encodePayloadHash, _ := checksumHasher(record.ChecksumAlgorithm)
			if payloadHash != nil {
				payloadSource = io.TeeReader(tr, payloadHash)
				validatePayload = func() error {
					if encodePayloadHash(payloadHash.Sum(nil)) != record.Checksum {
						return fmt.Errorf("archive object %q payload checksum does not match metadata", record.Key)
					}
					return nil
				}
			}
		}
		payload := &exactSizeReader{
			source:    payloadSource,
			expected:  record.Size,
			remaining: record.Size,
			validate:  validatePayload,
		}

		desc := blob.Key(record.Key)
		existing, existingState, err := store.OpenReader(ctx, desc)
		if err == nil {
			equal, compareErr := compareArchiveObject(
				ctx,
				payload,
				record,
				store,
				desc,
				existing,
				existingState,
				compare,
			)
			if compareErr != nil {
				return compareErr
			}
			if !equal {
				return fmt.Errorf("existing destination object %q differs from archive", record.Key)
			}
			count++
			total += record.Size
			if onObject != nil {
				onObject(record.Size)
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		written, err := store.Put(
			ctx,
			desc,
			payload,
			blob.Metadata{ContentType: record.ContentType, Filename: record.Filename},
			record.LastModified,
			record.Size,
		)
		if err != nil {
			return err
		}
		if written != record.Size {
			return fmt.Errorf("destination accepted %d bytes for %q, expected %d", written, record.Key, record.Size)
		}
		count++
		total += record.Size
		if onObject != nil {
			onObject(record.Size)
		}
	}
}

func writeTarJSON(tw *tar.Writer, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o600,
		Size:     int64(len(data)),
		ModTime:  time.Unix(0, 0).UTC(),
		Typeflag: tar.TypeReg,
	}); err != nil {
		return err
	}
	written, err := tw.Write(data)
	if err == nil && written != len(data) {
		err = io.ErrShortWrite
	}
	return err
}

func decodeTarJSON(reader io.Reader, size int64, target any) error {
	if size < 0 || size > 16<<20 {
		return fmt.Errorf("invalid JSON archive member size %d", size)
	}
	data, err := io.ReadAll(io.LimitReader(reader, size+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != size {
		return fmt.Errorf("truncated JSON archive member: got %d bytes, want %d", len(data), size)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("JSON archive member contains trailing data")
		}
		return err
	}
	return nil
}

func validateBlobKey(key string) error {
	if key == "" || strings.ContainsRune(key, 0) {
		return fmt.Errorf("invalid empty or NUL-containing blob key")
	}
	if filepath.IsAbs(key) {
		return fmt.Errorf("blob key %q must not be absolute", key)
	}
	for _, component := range strings.FieldsFunc(key, func(r rune) bool { return r == '/' || r == '\\' }) {
		if component == "." || component == ".." {
			return fmt.Errorf("blob key %q contains a reserved path component", key)
		}
	}
	return nil
}

func compareArchiveObject(
	ctx context.Context,
	source io.Reader,
	record archiveObject,
	store objectStore,
	desc blob.Descriptor,
	existing io.ReadCloser,
	existingState storedMetadata,
	mode string,
) (equal bool, retErr error) {
	defer closeInto(&retErr, existing.Close)
	sourceSize, sourceDigest, err := digestPayload(ctx, source)
	if err != nil {
		return false, err
	}
	if mode == "metadata" || mode == "payload-metadata" {
		if !existingState.MetadataAvailable {
			return false, fmt.Errorf("transferable metadata is unavailable for %q", record.Key)
		}
		archiveState := storedMetadata{
			Metadata: blob.Metadata{
				ContentType: record.ContentType,
				Filename:    record.Filename,
			},
			Stat: blob.Stat{
				LastModified: record.LastModified,
			},
			MetadataAvailable:        true,
			LastModifiedTransferable: true,
		}
		if !equalStoredMetadata(archiveState, existingState) {
			return false, nil
		}
	}
	if mode == "metadata" {
		return true, nil
	}
	if mode == "checksum" {
		stat, _, _, err := store.Inspect(ctx, desc)
		if err == nil && stat.Size == record.Size && stat.Checksum != "" && record.Checksum != "" &&
			normalizeChecksumAlgorithm(stat.ChecksumAlgorithm) ==
				normalizeChecksumAlgorithm(record.ChecksumAlgorithm) {
			return stat.Checksum == record.Checksum, nil
		}
	}
	existingSize, existingDigest, err := digestPayload(ctx, existing)
	if err != nil {
		return false, err
	}
	return sourceSize == existingSize && sourceDigest == existingDigest, nil
}
