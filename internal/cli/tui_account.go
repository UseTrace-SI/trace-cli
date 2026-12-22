package cli

import (
	"context"
	"os"

	"github.com/UseTrace-SI/trace-cli/internal/syncclient"
	"github.com/UseTrace-SI/trace-cli/internal/tui"
)

// defaultEndpointURL is the platform to sign in to when none was given.
func defaultEndpointURL() string {
	if endpoint := os.Getenv("TRACE_SYNC_URL"); endpoint != "" {
		return endpoint
	}
	return defaultSyncEndpoint
}

// StartLogin runs the same sign-in as `trace login`, or as `trace connect` for
// one project, with the code shown inside the TUI.
func (s *cliTUIService) StartLogin(ctx context.Context, project bool) (tui.LoginFlow, error) {
	var (
		cfg  syncclient.Config
		flow syncclient.Pairing
		err  error
	)
	if project {
		cfg, flow, err = beginProjectConnect(ctx, s.root, "", defaultEndpointURL(), "")
	} else {
		cfg, flow, err = beginDeviceLogin(ctx, defaultEndpointURL(), "")
	}
	if err != nil {
		return tui.LoginFlow{}, err
	}
	return tui.LoginFlow{
		Code:      flow.UserCode,
		URL:       flow.VerificationURI,
		ExpiresAt: flow.ExpiresAt,
		Project:   project,
		Opened:    openLoginBrowser(flow.VerificationURI),
		Wait: func(ctx context.Context) error {
			if project {
				return finishProjectConnect(ctx, s.root, cfg, flow)
			}
			return finishDeviceLogin(ctx, cfg, flow)
		},
	}, nil
}

func (s *cliTUIService) OpenURL(target string) bool { return openLoginBrowser(target) }
