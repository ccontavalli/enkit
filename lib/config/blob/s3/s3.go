// Package s3 provides a lean S3-backed blob store that returns presigned URLs.
//
// For parallel uploads/downloads, use HTTP range requests with DownloadURL and
// multipart uploads with UploadURL. Multipart uploads can be supported by
// adding helpers that return presigned URLs for UploadPart and CompleteMultipart.
package s3

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/ccontavalli/enkit/lib/config"
	"github.com/ccontavalli/enkit/lib/config/blob"
)

const (
	defaultExpiry = 15 * time.Minute
)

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
		return blob.Stat{}, normalizeS3NotExist(err, false)
	}
	return statFromHead(head)
}

func (s *Store) DownloadURL(desc blob.Descriptor, mods ...blob.DownloadModifier) (*url.URL, error) {
	key, err := s.objectKey(desc.Key())
	if err != nil {
		return nil, err
	}
	opts := &blob.DownloadOptions{Headers: http.Header{}}
	if err := blob.DownloadModifiers(mods).Apply(opts); err != nil {
		return nil, err
	}

	input := &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}
	for name, values := range opts.Headers {
		if len(values) != 1 {
			return nil, fmt.Errorf("S3 download header %q requires exactly one value", name)
		}
		value := values[0]
		switch http.CanonicalHeaderKey(name) {
		case "Cache-Control":
			input.ResponseCacheControl = aws.String(value)
		case "Content-Disposition":
			input.ResponseContentDisposition = aws.String(value)
		case "Content-Encoding":
			input.ResponseContentEncoding = aws.String(value)
		case "Content-Language":
			input.ResponseContentLanguage = aws.String(value)
		case "Content-Type":
			input.ResponseContentType = aws.String(value)
		case "Expires":
			expires, err := http.ParseTime(value)
			if err != nil {
				return nil, fmt.Errorf("S3 download header %q requires an HTTP date: %w", name, err)
			}
			input.ResponseExpires = aws.Time(expires)
		default:
			return nil, fmt.Errorf("S3 download does not support response header %q", name)
		}
	}

	resp, err := s.presign.PresignGetObject(context.Background(), input, func(po *s3.PresignOptions) {
		po.Expires = s.expiry
	})
	if err != nil {
		return nil, err
	}
	return url.Parse(resp.URL)
}

func (s *Store) UploadURL(desc blob.Descriptor, mods ...blob.UploadModifier) (*url.URL, http.Header, error) {
	key, err := s.objectKey(desc.Key())
	if err != nil {
		return nil, nil, err
	}
	opts := &blob.UploadOptions{Headers: http.Header{}}
	if err := blob.UploadModifiers(mods).Apply(opts); err != nil {
		return nil, nil, err
	}

	input := &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}

	resp, err := s.presign.PresignPutObject(context.Background(), input, func(po *s3.PresignOptions) {
		po.Expires = s.expiry
		po.ClientOptions = append(po.ClientOptions, withS3RequestHeaders(opts.Headers))
	})
	if err != nil {
		return nil, nil, err
	}
	u, err := url.Parse(resp.URL)
	if err != nil {
		return nil, nil, err
	}
	return u, resp.SignedHeader, nil
}

func withS3RequestHeaders(headers http.Header) func(*s3.Options) {
	return func(opts *s3.Options) {
		for name, values := range headers {
			for _, value := range values {
				opts.APIOptions = append(opts.APIOptions, smithyhttp.AddHeaderValue(name, value))
			}
		}
	}
}

func (s *Store) Delete(desc blob.Descriptor) error {
	key, err := s.objectKey(desc.Key())
	if err != nil {
		return err
	}
	_, err = s.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket:  aws.String(s.bucket),
		Key:     aws.String(key),
		IfMatch: aws.String("*"),
	})
	return normalizeS3NotExist(err, true)
}

func normalizeS3NotExist(err error, conditionalDelete bool) error {
	if err == nil {
		return nil
	}
	var responseError interface{ HTTPStatusCode() int }
	if errors.As(err, &responseError) {
		status := responseError.HTTPStatusCode()
		if status == http.StatusNotFound || conditionalDelete && status == http.StatusPreconditionFailed {
			return errors.Join(os.ErrNotExist, err)
		}
	}
	var apiError interface{ ErrorCode() string }
	if errors.As(err, &apiError) {
		switch apiError.ErrorCode() {
		case "NoSuchKey", "NotFound":
			return errors.Join(os.ErrNotExist, err)
		case "PreconditionFailed":
			if conditionalDelete {
				return errors.Join(os.ErrNotExist, err)
			}
		}
	}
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

var _ blob.Store = (*Store)(nil)
var _ blob.Workspace = (*Workspace)(nil)
