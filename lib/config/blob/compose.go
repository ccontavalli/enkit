package blob

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"time"
)

const serveComposeSessionVersion = 1

type serveComposeSession struct {
	Version     int    `json:"v"`
	Target      string `json:"t"`
	Token       string `json:"i"`
	Filename    string `json:"f,omitempty"`
	ContentType string `json:"c,omitempty"`
}

func validateComposeSources(sources []ComposeSource) error {
	if len(sources) == 0 {
		return fmt.Errorf("composition part requires at least one source")
	}
	for index, source := range sources {
		if source.Descriptor == nil || source.Descriptor.Key() == "" {
			return fmt.Errorf("composition source %d requires a key", index)
		}
		if source.Offset < 0 || source.Size <= 0 || source.Offset > math.MaxInt64-source.Size {
			return fmt.Errorf("composition source %d requires a non-negative offset and positive size", index)
		}
	}
	return nil
}

func encodeServeComposeSession(session serveComposeSession) (ComposeSession, error) {
	raw, err := json.Marshal(session)
	if err != nil {
		return ComposeSession{}, err
	}
	return ComposeSession{ID: base64.RawURLEncoding.EncodeToString(raw)}, nil
}

func decodeServeComposeSession(session ComposeSession) (serveComposeSession, error) {
	raw, err := base64.RawURLEncoding.DecodeString(session.ID)
	if err != nil {
		return serveComposeSession{}, fmt.Errorf("decode composition session: %w", err)
	}
	var decoded serveComposeSession
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return serveComposeSession{}, fmt.Errorf("decode composition session: %w", err)
	}
	if decoded.Version != serveComposeSessionVersion || decoded.Target == "" || decoded.Token == "" {
		return serveComposeSession{}, fmt.Errorf("unsupported composition session")
	}
	return decoded, nil
}

func serveComposeToken(target string) string {
	sum := sha256.Sum256([]byte("enkit-blob-compose-v1\x00" + target))
	return hex.EncodeToString(sum[:16])
}

func serveComposePartKey(session serveComposeSession, partNumber int) string {
	return fmt.Sprintf("\x00enkit-compose\x00%s\x00%08d", session.Token, partNumber)
}

func (s *ServeStore) BeginCompose(ctx context.Context, target Descriptor, opts ...TransferOption) (ComposeSession, error) {
	if err := ctx.Err(); err != nil {
		return ComposeSession{}, err
	}
	if target == nil || target.Key() == "" {
		return ComposeSession{}, fmt.Errorf("composition target is required")
	}
	params := TransferOptions(opts).Apply()
	return encodeServeComposeSession(serveComposeSession{
		Version:     serveComposeSessionVersion,
		Target:      target.Key(),
		Token:       serveComposeToken(target.Key()),
		Filename:    params.Filename,
		ContentType: params.ContentType,
	})
}

func (s *ServeStore) ComposePart(ctx context.Context, opaque ComposeSession, partNumber int, sources []ComposeSource) (size int64, resultErr error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if partNumber < 1 {
		return 0, fmt.Errorf("composition part number must be positive")
	}
	if err := validateComposeSources(sources); err != nil {
		return 0, err
	}
	session, err := decodeServeComposeSession(opaque)
	if err != nil {
		return 0, err
	}
	writer, err := s.layout.Writer(serveComposePartKey(session, partNumber))
	if err != nil {
		return 0, err
	}
	abort := true
	defer func() {
		if abort {
			_ = writer.Abort()
		}
	}()
	hash := sha256.New()
	out := io.MultiWriter(writer.Payload(), hash)
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		reader, err := s.layout.Reader(source.Descriptor.Key())
		if err != nil {
			return 0, err
		}
		copied, copyErr := copyComposeRange(out, reader.Payload(), source.Offset, source.Size)
		closeErr := reader.Close()
		if copyErr != nil {
			return 0, copyErr
		}
		if closeErr != nil {
			return 0, closeErr
		}
		size += copied
	}
	state := &serveObjectMetadata{Stat: Stat{
		Size:              size,
		LastModified:      time.Now(),
		Checksum:          base64.StdEncoding.EncodeToString(hash.Sum(nil)),
		ChecksumAlgorithm: statChecksumAlgorithm,
	}}
	if err := writer.Metadata(state); err != nil && !errors.Is(err, ErrMetadataUnsupported) {
		return 0, err
	}
	abort = false
	if err := writer.Commit(); err != nil {
		return 0, err
	}
	return size, nil
}

func copyComposeRange(dst io.Writer, src io.Reader, offset int64, size int64) (int64, error) {
	if seeker, ok := src.(io.Seeker); ok {
		if _, err := seeker.Seek(offset, io.SeekStart); err != nil {
			return 0, err
		}
	} else if offset > 0 {
		if _, err := io.CopyN(io.Discard, src, offset); err != nil {
			return 0, err
		}
	}
	written, err := io.CopyN(dst, src, size)
	if err != nil {
		return written, fmt.Errorf("composition source ended after %d of %d bytes: %w", written, size, err)
	}
	return written, nil
}

func (s *ServeStore) CompleteCompose(ctx context.Context, opaque ComposeSession, partCount int) (stat Stat, resultErr error) {
	if err := ctx.Err(); err != nil {
		return Stat{}, err
	}
	if partCount < 1 {
		return Stat{}, fmt.Errorf("composition requires at least one part")
	}
	session, err := decodeServeComposeSession(opaque)
	if err != nil {
		return Stat{}, err
	}
	writer, err := s.layout.Writer(session.Target)
	if err != nil {
		return Stat{}, err
	}
	abort := true
	defer func() {
		if abort {
			_ = writer.Abort()
		}
	}()
	hash := sha256.New()
	out := io.MultiWriter(writer.Payload(), hash)
	for partNumber := 1; partNumber <= partCount; partNumber++ {
		if err := ctx.Err(); err != nil {
			return Stat{}, err
		}
		reader, err := s.layout.Reader(serveComposePartKey(session, partNumber))
		if err != nil {
			return Stat{}, fmt.Errorf("open composition part %d: %w", partNumber, err)
		}
		copied, copyErr := io.Copy(out, reader.Payload())
		closeErr := reader.Close()
		if copyErr != nil {
			return Stat{}, copyErr
		}
		if closeErr != nil {
			return Stat{}, closeErr
		}
		stat.Size += copied
	}
	stat.LastModified = time.Now()
	stat.Checksum = base64.StdEncoding.EncodeToString(hash.Sum(nil))
	stat.ChecksumAlgorithm = statChecksumAlgorithm
	state := &serveObjectMetadata{
		Metadata: Metadata{Filename: session.Filename, ContentType: session.ContentType},
		Stat:     stat,
	}
	if err := writer.Metadata(state); err != nil && !errors.Is(err, ErrMetadataUnsupported) {
		return Stat{}, err
	}
	abort = false
	if err := writer.Commit(); err != nil {
		return Stat{}, err
	}
	return stat, nil
}

func (s *ServeStore) AbortCompose(ctx context.Context, opaque ComposeSession, partCount int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	session, err := decodeServeComposeSession(opaque)
	if err != nil {
		return err
	}
	if partCount < 0 {
		return fmt.Errorf("composition part count cannot be negative")
	}
	var firstErr error
	for partNumber := 1; partNumber <= partCount; partNumber++ {
		err := s.layout.Delete(serveComposePartKey(session, partNumber))
		if err == nil || os.IsNotExist(err) {
			continue
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

var _ Composer = (*ServeStore)(nil)
