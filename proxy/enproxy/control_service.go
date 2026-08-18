package enproxy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ccontavalli/enkit/lib/config/marshal"
	controlpb "github.com/ccontavalli/enkit/proxy/enproxy/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type controlService struct {
	controlpb.UnimplementedEnproxyControlServer
	ep *Enproxy
}

type controlConfigFormats struct {
	input  string
	output string
}

func newControlService(ep *Enproxy) *controlService {
	return &controlService{ep: ep}
}

func (svc *controlService) GetActiveConfig(ctx context.Context, req *controlpb.GetActiveConfigRequest) (*controlpb.GetActiveConfigResponse, error) {
	_ = ctx
	return activeConfigResponse(svc.ep.GetActiveConfig(), req.GetFormat())
}

func (svc *controlService) ValidateConfig(ctx context.Context, req *controlpb.ValidateConfigRequest) (*controlpb.ValidateConfigResponse, error) {
	_ = ctx
	formats, err := controlFormats(req.GetFormat(), req.GetOutputFormat())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	config, err := unmarshalConfig(req.GetConfigText(), formats.input)
	if err != nil {
		return &controlpb.ValidateConfigResponse{
			Valid: false,
			Error: err.Error(),
		}, nil
	}

	normalized, warnings, listenerPlan, err := svc.ep.ValidateConfigStruct(config)
	if err != nil {
		return &controlpb.ValidateConfigResponse{
			Valid: false,
			Error: err.Error(),
		}, nil
	}
	return successfulValidationResponse(normalized, warnings, listenerPlan, formats.output)
}

func successfulValidationResponse(normalized Config, warnings Warnings, listenerPlan ListenerPlan, outputFormat string) (*controlpb.ValidateConfigResponse, error) {
	editable := stripLegacyListeners(normalized)
	_, text, err := marshalConfig(editable, outputFormat)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	_, jsonText, err := marshalConfig(editable, "json")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	_, effectiveText, err := marshalConfig(normalized, outputFormat)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	_, effectiveJSONText, err := marshalConfig(normalized, "json")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &controlpb.ValidateConfigResponse{
		Valid:                    true,
		Warnings:                 []string(warnings),
		NormalizedConfigText:     text,
		NormalizedJsonConfigText: jsonText,
		ListenerPlan:             listenerPlanProto(listenerPlan),
		EffectiveConfigText:      effectiveText,
		EffectiveJsonConfigText:  effectiveJSONText,
	}, nil
}

func (svc *controlService) ApplyConfig(ctx context.Context, req *controlpb.ValidateConfigRequest) (*controlpb.GetActiveConfigResponse, error) {
	_ = ctx
	formats, err := controlFormats(req.GetFormat(), req.GetOutputFormat())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	config, err := unmarshalConfig(req.GetConfigText(), formats.input)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := svc.ep.ApplyConfigStruct(config); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return activeConfigResponse(svc.ep.GetActiveConfig(), formats.output)
}

func (svc *controlService) ValidateAndWriteConfig(ctx context.Context, req *controlpb.ValidateConfigRequest) (*controlpb.ValidateConfigResponse, error) {
	_ = ctx
	formats, err := controlFormats(req.GetFormat(), req.GetOutputFormat())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	config, err := unmarshalConfig(req.GetConfigText(), formats.input)
	if err != nil {
		return &controlpb.ValidateConfigResponse{
			Valid: false,
			Error: err.Error(),
		}, nil
	}
	normalized, warnings, listenerPlan, err := svc.ep.ValidateConfigStruct(config)
	if err != nil {
		return &controlpb.ValidateConfigResponse{
			Valid: false,
			Error: err.Error(),
		}, nil
	}
	response, err := successfulValidationResponse(normalized, warnings, listenerPlan, formats.output)
	if err != nil {
		return nil, err
	}
	if err := svc.ep.writeConfigStruct(normalized); err != nil {
		if errors.Is(err, errConfigStoreUnavailable) {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return response, nil
}

func (svc *controlService) ReadAndApplyConfig(ctx context.Context, req *controlpb.ReadAndApplyConfigRequest) (*controlpb.GetActiveConfigResponse, error) {
	_ = ctx
	format, _, err := marshallerForControlFormat(req.GetFormat())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := svc.ep.ReadAndApplyConfig(); err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return activeConfigResponse(svc.ep.GetActiveConfig(), format)
}

func normalizeControlFormat(format string) string {
	format = strings.ToLower(strings.TrimSpace(format))
	switch format {
	case "", "yml":
		return "yaml"
	default:
		return format
	}
}

func marshallerForControlFormat(format string) (string, marshal.FileMarshaller, error) {
	format = normalizeControlFormat(format)
	switch format {
	case "json":
		return format, &marshal.PrettyJsonEncoder{}, nil
	case "yaml", "toml":
		marshaller := marshal.ByFormat(format)
		if marshaller == nil {
			return "", nil, fmt.Errorf("unknown config format %q", format)
		}
		return format, marshaller, nil
	default:
		return "", nil, fmt.Errorf("unknown config format %q; expected yaml, json, or toml", format)
	}
}

func controlFormats(inputFormat, outputFormat string) (controlConfigFormats, error) {
	input, _, err := marshallerForControlFormat(inputFormat)
	if err != nil {
		return controlConfigFormats{}, err
	}
	output := input
	if strings.TrimSpace(outputFormat) != "" {
		output, _, err = marshallerForControlFormat(outputFormat)
		if err != nil {
			return controlConfigFormats{}, err
		}
	}
	return controlConfigFormats{input: input, output: output}, nil
}

func marshalConfig(config Config, format string) (string, string, error) {
	format, marshaller, err := marshallerForControlFormat(format)
	if err != nil {
		return "", "", err
	}
	data, err := marshaller.Marshal(config)
	if err != nil {
		return "", "", err
	}
	return format, string(data), nil
}

func unmarshalConfig(text, format string) (Config, error) {
	_, marshaller, err := marshallerForControlFormat(format)
	if err != nil {
		return Config{}, err
	}
	var config Config
	if err := marshaller.Unmarshal([]byte(text), &config); err != nil {
		return Config{}, err
	}
	return config, nil
}

func activeConfigResponse(active ActiveConfig, requestedFormat string) (*controlpb.GetActiveConfigResponse, error) {
	appliedAt := active.AppliedAt.Unix()
	if active.AppliedAt.IsZero() {
		appliedAt = 0
	}
	editable := stripLegacyListeners(active.Config)
	format, text, err := marshalConfig(editable, requestedFormat)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	_, jsonText, err := marshalConfig(editable, "json")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	_, effectiveText, err := marshalConfig(active.Config, requestedFormat)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	_, effectiveJSONText, err := marshalConfig(active.Config, "json")
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &controlpb.GetActiveConfigResponse{
		Format:                  format,
		ConfigText:              text,
		Warnings:                []string(active.Warnings),
		AppliedGeneration:       active.AppliedGeneration,
		AppliedAtUnixSeconds:    appliedAt,
		ConfigStore:             active.ConfigStore,
		JsonConfigText:          jsonText,
		ListenerStatus:          listenerStatusProto(active.ListenerStatus),
		ListenerErrors:          listenerErrorsProto(active.ListenerErrors),
		EffectiveConfigText:     effectiveText,
		EffectiveJsonConfigText: effectiveJSONText,
	}, nil
}

func listenerPlanProto(plan ListenerPlan) *controlpb.ListenerPlan {
	out := &controlpb.ListenerPlan{
		Entries:    make([]*controlpb.ListenerPlanEntry, 0, len(plan.Entries)),
		Generation: plan.Generation,
	}
	for _, entry := range plan.Entries {
		out.Entries = append(out.Entries, &controlpb.ListenerPlanEntry{
			ChangeOperation: string(entry.ChangeOperation),
			Current:         listenerRefProto(entry.Current),
			Desired:         listenerRefProto(entry.Desired),
			SocketReused:    entry.SocketReused,
			Message:         entry.Message,
		})
	}
	return out
}

func listenerRefProto(ref ListenerRef) *controlpb.ListenerRef {
	if ref.Name == "" && ref.Key == "" && ref.BindConfig == "" && ref.BindAssigned == "" && len(ref.Muxes) == 0 {
		return nil
	}
	return &controlpb.ListenerRef{
		Name:         ref.Name,
		Key:          ref.Key,
		BindConfig:   ref.BindConfig,
		BindAssigned: ref.BindAssigned,
		Muxes:        append([]string{}, ref.Muxes...),
	}
}

func listenerStatusProto(statuses []ListenerStatus) []*controlpb.ListenerStatus {
	out := make([]*controlpb.ListenerStatus, 0, len(statuses))
	for _, status := range statuses {
		out = append(out, &controlpb.ListenerStatus{
			Current:           listenerRefProto(status.Current),
			TlsMode:           status.TLSMode,
			RedirectMode:      status.Redirect,
			SourceLegacyFlags: status.SourceLegacyFlags,
			Message:           status.Message,
		})
	}
	return out
}

func listenerErrorsProto(listenerErrors []ListenerError) []*controlpb.ListenerError {
	out := make([]*controlpb.ListenerError, 0, len(listenerErrors))
	for _, listenerError := range listenerErrors {
		out = append(out, &controlpb.ListenerError{
			Listener:  listenerRefProto(listenerError.Listener),
			Operation: listenerError.Operation,
			Message:   listenerError.Message,
		})
	}
	return out
}
