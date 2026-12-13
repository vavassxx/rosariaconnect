package rosaria_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/api"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

func TestGoSDKOverUnixSocketAndTCP(t *testing.T) {
	tmp := t.TempDir()
	st, err := storage.OpenNetwork(filepath.Join(tmp, "sdk.db"), types.NetworkRegtest)
	if err != nil {
		t.Fatalf("OpenNetwork: %v", err)
	}
	defer st.Close()

	sock := filepath.Join(tmp, "rosaria.sock")
	srv, err := api.NewServer(api.Config{
		ListenAddr: "unix://" + sock,
		NetworkID:  types.NetworkRegtest,
		AllowWrite: true,
	}, st, mempool.New(mempool.DefaultConfig()), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close(context.Background())

	client := rosaria.NewClient("unix://"+sock, "")
	info, err := client.GetNetworkInfo(context.Background())
	if err != nil {
		t.Fatalf("GetNetworkInfo over unix: %v", err)
	}
	if info.APIVersion != "v1" || info.NetworkID != types.NetworkRegtest {
		t.Fatalf("unexpected info: %+v", info)
	}
	fee, err := client.EstimateFee(context.Background(), 350)
	if err != nil || fee == 0 {
		t.Fatalf("EstimateFee: fee=%d err=%v", fee, err)
	}
}
