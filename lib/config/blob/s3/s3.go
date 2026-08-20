// Package s3 provides a lean S3-backed blob store that returns presigned URLs.
//
// For parallel uploads/downloads, use HTTP range requests with DownloadURL and
// multipart uploads with UploadURL. Composer provides durable multipart
// assembly from immutable ranges already stored in the same bucket.
package s3

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscfg "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
)

const (
	defaultExpiry         = 15 * time.Minute
	composeSessionVersion = 1
	composeMetadataKey    = "enkit-compose-id"
)

type composeSession struct {
	Version  int    `json:"v"`
	Key      string `json:"k"`
	UploadID string `json:"u"`
	Token    string `json:"i"`
}

type Store struct {
	client  *s3.Client
	presign *s3.PresignClient
	bucket  string
	prefix  string
	expiry  time.Duration
	codec   config.KeyCodec
}

// Workspace opens S3 stores scoped by application and namespace.
type Workspace struct {
	mu         sync.Mutex
	store      *Store
	scopeCodec config.KeyCodec
}

type options struct {
	bucket     string
	region     string
	prefix     string
	endpoint   string
	pathStyle  bool
	expiry     time.Duration
	creds      aws.CredentialsProvider
	httpClient *http.Client
	keyCodec   config.KeyCodec
}

type Option func(*options) error

type Options []Option

func (opts Options) Apply(target *options) error {
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(target); err != nil {
			return err
		}
	}
	return nil
}

func WithBucket(bucket string) Option {
	return func(o *options) error {
		o.bucket = bucket
		return nil
	}
}

func WithRegion(region string) Option {
	return func(o *options) error {
		o.region = region
		return nil
	}
}

func WithPrefix(prefix string) Option {
	return func(o *options) error {
		o.prefix = prefix
		return nil
	}
}

func WithEndpoint(endpoint string) Option {
	return func(o *options) error {
		o.endpoint = endpoint
		return nil
	}
}

func WithPathStyle(pathStyle bool) Option {
	return func(o *options) error {
		o.pathStyle = pathStyle
		return nil
	}
}

func WithExpiry(expiry time.Duration) Option {
	return func(o *options) error {
		o.expiry = expiry
		return nil
	}
}

func WithCredentials(accessKey, secretKey, sessionToken string) Option {
	return func(o *options) error {
		o.creds = credentials.NewStaticCredentialsProvider(accessKey, secretKey, sessionToken)
		return nil
	}
}

func WithHTTPClient(client *http.Client) Option {
	return func(o *options) error {
		o.httpClient = client
		return nil
	}
}

// WithKeyCodec sets the physical representation of flat logical blob keys.
func WithKeyCodec(codec config.KeyCodec) Option {
	return func(o *options) error {
		if codec == nil {
			return fmt.Errorf("S3 key codec is required")
		}
		o.keyCodec = codec
		return nil
	}
}

// New creates a new S3-backed blob store.
func New(mods ...Option) (*Store, error) {
	opts := options{
		expiry:   defaultExpiry,
		keyCodec: config.DefaultKeyCodec(),
	}
	if err := Options(mods).Apply(&opts); err != nil {
		return nil, err
	}
	if opts.bucket == "" {
		return nil, fmt.Errorf("bucket is required")
	}

	ctx := context.Background()
	loadOpts := []func(*awscfg.LoadOptions) error{}
	if opts.region != "" {
		loadOpts = append(loadOpts, awscfg.WithRegion(opts.region))
	}
	if opts.creds != nil {
		loadOpts = append(loadOpts, awscfg.WithCredentialsProvider(opts.creds))
	}
	if opts.httpClient != nil {
		loadOpts = append(loadOpts, awscfg.WithHTTPClient(opts.httpClient))
	}

	cfg, err := awscfg.LoadDefaultConfig(ctx, loadOpts...)
	if err != nil {
		return nil, err
	}

	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if opts.endpoint != "" {
			o.EndpointResolver = s3.EndpointResolverFromURL(opts.endpoint)
		}
		o.UsePathStyle = opts.pathStyle
	})
	presign := s3.NewPresignClient(client)

	return &Store{
		client:  client,
		presign: presign,
		bucket:  opts.bucket,
		prefix:  cleanPrefix(opts.prefix),
		expiry:  opts.expiry,
		codec:   opts.keyCodec,
	}, nil
}

// NewWorkspace creates a namespace-opening blob workspace backed by S3.
func NewWorkspace(mods ...Option) (blob.Workspace, error) {
	store, err := New(mods...)
	if err != nil {
		return nil, err
	}
	return &Workspace{store: store, scopeCodec: config.DefaultKeyCodec()}, nil
}

// Open returns a lightweight S3 store scoped by application and namespace.
func (w *Workspace) Open(name string, namespace ...string) (blob.Store, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.store == nil {
		return nil, fs.ErrClosed
	}
	components, err := config.EncodeScope(w.scopeCodec, name, namespace...)
	if err != nil {
		return nil, err
	}
	prefix := w.store.prefix
	for _, component := range components {
		prefix += component + "/"
	}

	store := *w.store
	store.prefix = prefix
	return &store, nil
}

// Close releases the workspace. S3 clients do not require explicit closing.
func (w *Workspace) Close() error {
	w.mu.Lock()
	w.store = nil
	w.mu.Unlock()
	return nil
}

func (s *Store) List(mods ...blob.ListModifier) ([]blob.Descriptor, error) {
	opts := &blob.ListOptions{}
	if err := blob.ListModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}
	ctx := context.Background()
	input := &s3.ListObjectsV2Input{
		Bucket: aws.String(s.bucket),
	}
	if s.prefix != "" {
		input.Prefix = aws.String(s.prefix)
	}

	var out []blob.Descriptor
	p := s3.NewListObjectsV2Paginator(s.client, input)
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, obj := range page.Contents {
			if obj.Key == nil {
				continue
			}
			physical := strings.TrimPrefix(*obj.Key, s.prefix)
			if physical == "" {
				continue
			}
			key, err := s.codec.Decode(physical)
			if err != nil {
				return nil, err
			}
			desc := blob.Key(key)
			if opts.Key != nil {
				if err := opts.Key(desc, nil); err != nil {
					return nil, err
				}
			} else {
				out = append(out, desc)
			}
		}
	}
	return opts.Finalize(out)
}

func statFromHead(out *s3.HeadObjectOutput) (blob.Stat, error) {
	stat := blob.Stat{}
	if out == nil {
		return stat, fmt.Errorf("missing head object response")
	}
	if out.ContentLength != nil {
		stat.Size = *out.ContentLength
	}
	if out.LastModified != nil {
		stat.LastModified = *out.LastModified
	}
	if out.ChecksumCRC64NVME != nil && *out.ChecksumCRC64NVME != "" {
		stat.Checksum = *out.ChecksumCRC64NVME
		stat.ChecksumAlgorithm = "crc64nvme"
	}
	if stat.Checksum == "" {
		return blob.Stat{}, fmt.Errorf("object has no backend checksum metadata")
	}
	return stat, nil
}

func (s *Store) Stat(desc blob.Descriptor) (blob.Stat, error) {
	ctx := context.Background()
	key, err := s.objectKey(desc.Key())
	if err != nil {
		return blob.Stat{}, err
	}
	head, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket:       aws.String(s.bucket),
		Key:          aws.String(key),
		ChecksumMode: types.ChecksumModeEnabled,
	})
	if err != nil {
		return blob.Stat{}, err
	}
	return statFromHead(head)
}

func (s *Store) DownloadURL(desc blob.Descriptor, opts ...blob.TransferOption) (*url.URL, error) {
	key, err := s.objectKey(desc.Key())
	if err != nil {
		return nil, err
	}
	params := blob.TransferOptions(opts).Apply()

	input := &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}
	if params.ContentType != "" {
		input.ResponseContentType = aws.String(params.ContentType)
	}
	if params.Filename != "" {
		input.ResponseContentDisposition = aws.String(contentDisposition(params.Filename))
	}

	resp, err := s.presign.PresignGetObject(context.Background(), input, func(po *s3.PresignOptions) {
		po.Expires = s.expiry
	})
	if err != nil {
		return nil, err
	}
	return url.Parse(resp.URL)
}

func (s *Store) UploadURL(desc blob.Descriptor, opts ...blob.TransferOption) (*url.URL, error) {
	key, err := s.objectKey(desc.Key())
	if err != nil {
		return nil, err
	}
	params := blob.TransferOptions(opts).Apply()

	input := &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}
	if params.ContentType != "" {
		input.ContentType = aws.String(params.ContentType)
	}
	if params.Filename != "" {
		input.ContentDisposition = aws.String(contentDisposition(params.Filename))
	}

	resp, err := s.presign.PresignPutObject(context.Background(), input, func(po *s3.PresignOptions) {
		po.Expires = s.expiry
	})
	if err != nil {
		return nil, err
	}
	return url.Parse(resp.URL)
}

func encodeComposeSession(session composeSession) (blob.ComposeSession, error) {
	raw, err := json.Marshal(session)
	if err != nil {
		return blob.ComposeSession{}, err
	}
	return blob.ComposeSession{ID: base64.RawURLEncoding.EncodeToString(raw)}, nil
}

func decodeComposeSession(session blob.ComposeSession) (composeSession, error) {
	raw, err := base64.RawURLEncoding.DecodeString(session.ID)
	if err != nil {
		return composeSession{}, fmt.Errorf("decode S3 composition session: %w", err)
	}
	var decoded composeSession
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return composeSession{}, fmt.Errorf("decode S3 composition session: %w", err)
	}
	if decoded.Version != composeSessionVersion || decoded.Key == "" || decoded.UploadID == "" || decoded.Token == "" {
		return composeSession{}, fmt.Errorf("unsupported S3 composition session")
	}
	return decoded, nil
}

func (s *Store) BeginCompose(ctx context.Context, target blob.Descriptor, opts ...blob.TransferOption) (blob.ComposeSession, error) {
	if target == nil || target.Key() == "" {
		return blob.ComposeSession{}, fmt.Errorf("composition target is required")
	}
	key, err := s.objectKey(target.Key())
	if err != nil {
		return blob.ComposeSession{}, err
	}
	// A target has one active composition. Clear abandoned uploads before
	// starting so a crash before the caller checkpoints the upload ID does not
	// leak unbounded multipart state.
	paginator := s3.NewListMultipartUploadsPaginator(s.client, &s3.ListMultipartUploadsInput{
		Bucket: aws.String(s.bucket),
		Prefix: aws.String(key),
	})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return blob.ComposeSession{}, err
		}
		for _, upload := range page.Uploads {
			if upload.Key == nil || upload.UploadId == nil || *upload.Key != key {
				continue
			}
			if _, err := s.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
				Bucket: aws.String(s.bucket), Key: aws.String(key), UploadId: upload.UploadId,
			}); err != nil && !strings.Contains(err.Error(), "NoSuchUpload") {
				return blob.ComposeSession{}, err
			}
		}
	}
	params := blob.TransferOptions(opts).Apply()
	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		return blob.ComposeSession{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	input := &s3.CreateMultipartUploadInput{
		Bucket:   aws.String(s.bucket),
		Key:      aws.String(key),
		Metadata: map[string]string{composeMetadataKey: token},
	}
	if params.ContentType != "" {
		input.ContentType = aws.String(params.ContentType)
	}
	if params.Filename != "" {
		input.ContentDisposition = aws.String(contentDisposition(params.Filename))
	}
	created, err := s.client.CreateMultipartUpload(ctx, input)
	if err != nil {
		return blob.ComposeSession{}, err
	}
	if created.UploadId == nil || *created.UploadId == "" {
		return blob.ComposeSession{}, fmt.Errorf("S3 multipart upload returned no upload ID")
	}
	return encodeComposeSession(composeSession{
		Version: composeSessionVersion, Key: key, UploadID: *created.UploadId, Token: token,
	})
}

func validateS3ComposeSources(sources []blob.ComposeSource) error {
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

func (s *Store) ComposePart(ctx context.Context, opaque blob.ComposeSession, partNumber int, sources []blob.ComposeSource) (int64, error) {
	if partNumber < 1 || int64(partNumber) > int64(math.MaxInt32) {
		return 0, fmt.Errorf("S3 composition part number must be from 1 through %d", int64(math.MaxInt32))
	}
	if err := validateS3ComposeSources(sources); err != nil {
		return 0, err
	}
	session, err := decodeComposeSession(opaque)
	if err != nil {
		return 0, err
	}
	temp, err := os.CreateTemp("", "enkit-s3-compose-part-*")
	if err != nil {
		return 0, err
	}
	name := temp.Name()
	defer os.Remove(name)
	defer temp.Close()
	var total int64
	for _, source := range sources {
		key, err := s.objectKey(source.Descriptor.Key())
		if err != nil {
			return 0, err
		}
		last := source.Offset + source.Size - 1
		object, err := s.client.GetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(s.bucket), Key: aws.String(key),
			Range: aws.String(fmt.Sprintf("bytes=%d-%d", source.Offset, last)),
		})
		if err != nil {
			return 0, err
		}
		copied, copyErr := io.CopyN(temp, object.Body, source.Size)
		closeErr := object.Body.Close()
		if copyErr != nil {
			return 0, fmt.Errorf("copy S3 composition source %q after %d of %d bytes: %w", source.Descriptor.Key(), copied, source.Size, copyErr)
		}
		if closeErr != nil {
			return 0, closeErr
		}
		total += copied
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	number := int32(partNumber)
	_, err = s.client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: aws.String(s.bucket), Key: aws.String(session.Key), UploadId: aws.String(session.UploadID),
		PartNumber: &number, ContentLength: aws.Int64(total), Body: temp,
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

func (s *Store) completedComposition(ctx context.Context, session composeSession) (blob.Stat, bool, error) {
	head, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(session.Key),
	})
	if err != nil {
		return blob.Stat{}, false, err
	}
	if head.Metadata == nil || head.Metadata[composeMetadataKey] != session.Token {
		return blob.Stat{}, false, nil
	}
	stat := blob.Stat{}
	if head.ContentLength != nil {
		stat.Size = *head.ContentLength
	}
	if head.LastModified != nil {
		stat.LastModified = *head.LastModified
	}
	return stat, true, nil
}

func (s *Store) CompleteCompose(ctx context.Context, opaque blob.ComposeSession, partCount int) (blob.Stat, error) {
	if partCount < 1 {
		return blob.Stat{}, fmt.Errorf("composition requires at least one part")
	}
	session, err := decodeComposeSession(opaque)
	if err != nil {
		return blob.Stat{}, err
	}
	paginator := s3.NewListPartsPaginator(s.client, &s3.ListPartsInput{
		Bucket: aws.String(s.bucket), Key: aws.String(session.Key), UploadId: aws.String(session.UploadID),
	})
	parts := make([]types.CompletedPart, 0, partCount)
	var total int64
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			if stat, completed, headErr := s.completedComposition(ctx, session); headErr == nil && completed {
				return stat, nil
			}
			return blob.Stat{}, err
		}
		for _, part := range page.Parts {
			if part.PartNumber == nil || part.ETag == nil {
				return blob.Stat{}, fmt.Errorf("S3 multipart upload returned an incomplete part")
			}
			parts = append(parts, types.CompletedPart{PartNumber: part.PartNumber, ETag: part.ETag})
			if part.Size != nil {
				total += *part.Size
			}
		}
	}
	if len(parts) != partCount {
		return blob.Stat{}, fmt.Errorf("composition has %d parts, want %d", len(parts), partCount)
	}
	for index, part := range parts {
		if part.PartNumber == nil || int(*part.PartNumber) != index+1 {
			return blob.Stat{}, fmt.Errorf("composition part %d is missing", index+1)
		}
	}
	if _, err := s.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(s.bucket), Key: aws.String(session.Key), UploadId: aws.String(session.UploadID),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	}); err != nil {
		if stat, completed, headErr := s.completedComposition(ctx, session); headErr == nil && completed {
			return stat, nil
		}
		return blob.Stat{}, err
	}
	return blob.Stat{Size: total, LastModified: time.Now()}, nil
}

func (s *Store) AbortCompose(ctx context.Context, opaque blob.ComposeSession, _ int) error {
	session, err := decodeComposeSession(opaque)
	if err != nil {
		return err
	}
	_, err = s.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: aws.String(s.bucket), Key: aws.String(session.Key), UploadId: aws.String(session.UploadID),
	})
	if err != nil && !strings.Contains(err.Error(), "NoSuchUpload") {
		return err
	}
	return nil
}

func (s *Store) Delete(desc blob.Descriptor) error {
	key, err := s.objectKey(desc.Key())
	if err != nil {
		return err
	}
	_, err = s.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	return err
}

func (s *Store) Close() error {
	return nil
}

func (s *Store) objectKey(key string) (string, error) {
	encoded, err := s.codec.Encode(key)
	if err != nil {
		return "", err
	}
	if s.prefix == "" {
		return encoded, nil
	}
	return s.prefix + encoded, nil
}

func cleanPrefix(prefix string) string {
	p := strings.TrimSpace(prefix)
	if p == "" {
		return ""
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

func contentDisposition(filename string) string {
	name := strings.ReplaceAll(filename, "\"", "")
	return fmt.Sprintf("attachment; filename=\"%s\"", name)
}

var _ blob.Store = (*Store)(nil)
var _ blob.Composer = (*Store)(nil)
var _ blob.Workspace = (*Workspace)(nil)
