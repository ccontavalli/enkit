package runtimebackend

import (
	"context"

	runtimepb "github.com/ccontavalli/enkit/lib/uiblocks/runtime/proto"
	"google.golang.org/grpc"
)

type Server struct {
	runtimepb.UnimplementedRuntimeDiagnosticsServer
	collector *Collector
}

func NewServer(collector *Collector) *Server {
	if collector == nil {
		panic("runtimebackend.NewServer requires a collector")
	}
	return &Server{collector: collector}
}

func Register(registrar grpc.ServiceRegistrar, server *Server) {
	if server == nil {
		panic("runtimebackend.Register requires a server")
	}
	runtimepb.RegisterRuntimeDiagnosticsServer(registrar, server)
}

func (s *Server) GetRuntimeDiagnostics(ctx context.Context, req *runtimepb.GetRuntimeDiagnosticsRequest) (*runtimepb.RuntimeDiagnosticsResponse, error) {
	_ = ctx
	return s.collector.Collect(req), nil
}
