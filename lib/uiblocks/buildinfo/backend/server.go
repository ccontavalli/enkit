package buildinfobackend

import (
	"context"

	buildinfopb "github.com/ccontavalli/enkit/lib/uiblocks/buildinfo/proto"
	"google.golang.org/grpc"
)

type Server struct {
	buildinfopb.UnimplementedBuildInfoServiceServer
	build *buildinfopb.BuildInfo
}

func NewServer() *Server {
	return &Server{build: Current()}
}

func Register(registrar grpc.ServiceRegistrar) {
	buildinfopb.RegisterBuildInfoServiceServer(registrar, NewServer())
}

func (s *Server) GetBuildInfo(ctx context.Context, req *buildinfopb.GetBuildInfoRequest) (*buildinfopb.BuildInfo, error) {
	_ = ctx
	_ = req
	return s.build, nil
}
