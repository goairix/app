package provider

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/registry"
)

type stalledRegistration struct {
	stopped *atomic.Int32
	total   int32
	ran     *atomic.Int32
}

func (h stalledRegistration) Stop()                                           { h.stopped.Add(1) }
func (h stalledRegistration) Update(context.Context, registry.Instance) error { return nil }
func (h stalledRegistration) Revoke(ctx context.Context) error {
	if h.stopped.Load() != h.total {
		return errors.New("revoke started before all handles stopped")
	}
	h.ran.Add(1)
	<-ctx.Done()
	return ctx.Err()
}
func TestShutdownWithEtcdUnavailable(t *testing.T) {
	var stopped, ran atomic.Int32
	p := &Publications{}
	for range 8 {
		p.handles = append(p.handles, stalledRegistration{&stopped, 8, &ran})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := p.Withdraw(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if ran.Load() != 8 || time.Since(start) > time.Second {
		t.Fatal("withdrawal exceeded shared budget")
	}
	_ = p.Withdraw(ctx)
	if stopped.Load() != 8 {
		t.Fatal("repeated shutdown stopped already released handles")
	}
}
func TestFixedAddressUsesNoRegistryClients(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.GRPC.Enabled = true
	off := false
	cfg.Etcd.GRPC.Enabled = &off
	p, err := NewPublications(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if p.http != nil || p.grpc != nil {
		t.Fatal("created registry backend for static address")
	}
}
