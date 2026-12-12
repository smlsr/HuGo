package main

import (
	"github.com/hugo-ai/hugo/internal/box/chrome"
	boxexec "github.com/hugo-ai/hugo/internal/box/exec"
	"github.com/hugo-ai/hugo/internal/box/files"
	boxpty "github.com/hugo-ai/hugo/internal/box/pty"
	"github.com/hugo-ai/hugo/internal/box/screen"
	"github.com/hugo-ai/hugo/internal/boxproto"
)

// ServerRegistrar wires additional RPC handlers (BOX-EXEC, BOX-FILES,
// BOX-CHROME, BOX-SCREEN, BOX-PTY) onto the hugo-boxd transport server at startup.
type ServerRegistrar func(srv *boxproto.Server) error

var serverRegistrars []ServerRegistrar

func registerServerHandler(fn ServerRegistrar) {
	if fn != nil {
		serverRegistrars = append(serverRegistrars, fn)
	}
}

func applyServerRegistrars(srv *boxproto.Server) error {
	for _, fn := range serverRegistrars {
		if err := fn(srv); err != nil {
			return err
		}
	}
	return nil
}

func init() {
	registerServerHandler(boxexec.Wire)
	registerServerHandler(chrome.WireServer)
	registerServerHandler(func(srv *boxproto.Server) error {
		svc, err := boxpty.NewService(boxpty.Config{})
		if err != nil {
			return err
		}
		svc.Register(srv)
		return nil
	})
	registerServerHandler(func(srv *boxproto.Server) error {
		_, err := files.Register(srv, files.Config{})
		return err
	})
	registerServerHandler(func(srv *boxproto.Server) error {
		svc, err := screen.NewService(screen.Config{})
		if err != nil {
			return err
		}
		svc.Register(srv)
		return nil
	})
}
