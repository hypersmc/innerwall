package collect

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/nolateral/nolateral/internal/contract"
	v1 "github.com/nolateral/nolateral/internal/gen/nolateral/v1"
)

type negotiationServer struct {
	v1.UnimplementedAgentServiceServer
	mode string
	records chan []*v1.FlowRecord
}

func (s *negotiationServer) ReportFlows(stream v1.AgentService_ReportFlowsServer) error {
	md, _ := metadata.FromIncomingContext(stream.Context())
	if s.mode != "legacy" && len(md.Get(contract.OutboundObservationHeader)) > 0 {
		if err := stream.SendHeader(metadata.Pairs(contract.OutboundObservationHeader,s.mode)); err != nil { return err }
	}
	var records []*v1.FlowRecord
	for {
		req,err := stream.Recv()
		if errors.Is(err, io.EOF) {
			s.records <- records
			return stream.SendAndClose(&v1.ReportFlowsResponse{AcceptedRecords:uint64(len(records))})
		}
		if err != nil { return err }
		records = append(records,req.GetRecords()...)
	}
}

func TestOutboundReportNegotiatesOnActualStream(t *testing.T) {
	for _, mode := range []string{"1","0","legacy"} {
		t.Run(mode,func(t *testing.T){
			server := &negotiationServer{mode:mode,records:make(chan []*v1.FlowRecord,4)}
			g := grpc.NewServer()
			v1.RegisterAgentServiceServer(g,server)
			lis,err := net.Listen("tcp","127.0.0.1:0")
			if err != nil { t.Fatal(err) }
			go func(){ _=g.Serve(lis) }()
			defer g.Stop()
			r := Reporter{Gaps:&Gaps{},Dial:func(context.Context)(v1.AgentServiceClient,io.Closer,error){
				cc,err:=grpc.NewClient(lis.Addr().String(),grpc.WithTransportCredentials(insecure.NewCredentials()))
				if err!=nil { return nil,nil,err }
				return v1.NewAgentServiceClient(cc),cc,nil
			}}
			w:=&Window{Start:time.Now().Add(-time.Minute),End:time.Now(),Records:[]*v1.FlowRecord{
				{Direction:v1.Direction_DIRECTION_INBOUND},{Direction:v1.Direction_DIRECTION_OUTBOUND},
			}}
			ctx,cancel:=context.WithTimeout(context.Background(),10*time.Second)
			defer cancel()
			accepted,err:=r.report(ctx,w,nil)
			want:=uint64(1)
			if mode=="1" { want=2 }
			if err!=nil || accepted!=want { t.Fatalf("report: accepted=%d err=%v",accepted,err) }
			select {
			case records:= <-server.records:
				if uint64(len(records))!=want || records[0].GetDirection()!=v1.Direction_DIRECTION_INBOUND { t.Fatalf("wire records: %v",records) }
				if want==2 && records[1].GetDirection()!=v1.Direction_DIRECTION_OUTBOUND { t.Fatal("missing outbound record") }
			case <-ctx.Done(): t.Fatal(ctx.Err())
			}
			if len(w.Records)!=2 { t.Fatal("original buffered window was mutated") }
		})
	}
}
