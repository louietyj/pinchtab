package handlers

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"

	"github.com/pinchtab/pinchtab/internal/bridge"
	"github.com/pinchtab/pinchtab/internal/config"
	"github.com/pinchtab/pinchtab/internal/navguard"
	"github.com/pinchtab/pinchtab/internal/netguard"
)

type navigateRuntimeGuard struct {
	mu          sync.Mutex
	mainFrameID string
	requestID   string
	blockedErr  error
}

func (g *navigateRuntimeGuard) noteMainDocumentRequest(frameID, requestID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.mainFrameID == "" {
		g.mainFrameID = frameID
	}
	if frameID == g.mainFrameID {
		g.requestID = requestID
	}
}

func (g *navigateRuntimeGuard) isMainDocumentResponse(requestID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.requestID != "" && requestID == g.requestID
}

func (g *navigateRuntimeGuard) setBlocked(err error) {
	if err == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.blockedErr == nil {
		g.blockedErr = err
	}
}

func (g *navigateRuntimeGuard) blocked() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.blockedErr
}

func installNavigateRuntimeGuardWithBridge(b bridge.BridgeAPI, tCtx context.Context, tCancel context.CancelFunc, target *navguard.ValidatedTarget, trustedCIDRs []*net.IPNet) (*navigateRuntimeGuard, error) {
	if target == nil || target.AllowInternal {
		return nil, nil
	}
	if err := b.EnableNetwork(tCtx); err != nil {
		return nil, fmt.Errorf("network enable: %w", err)
	}

	guard := &navigateRuntimeGuard{}
	b.ListenNetworkEvents(tCtx, bridge.NetworkEventHandler{
		OnRequestWillBeSent: func(frameID, requestID, resourceType string) {
			if resourceType != "Document" {
				return
			}
			guard.noteMainDocumentRequest(frameID, requestID)
		},
		OnResponseReceived: func(requestID, remoteIPAddress string) {
			if !guard.isMainDocumentResponse(requestID) {
				return
			}
			if err := navguard.ValidateRemoteIP(remoteIPAddress, trustedCIDRs, target.TrustedResolvedIP); err != nil {
				guard.setBlocked(err)
				tCancel()
			}
		},
	})
	return guard, nil
}

type validatedNavigateTarget = navguard.ValidatedTarget

func validateNavigateURL(raw string, allowFile bool) error {
	return navguard.ValidateURLAllowingFile(raw, allowFile)
}

// Per-call Validator construction is intentional: trusted CIDRs come from the
// per-request (target-scoped) effective config, not a static startup value.
func validateNavigateTarget(raw string, allowExplicitInternal bool, trustedResolveCIDRs []*net.IPNet, proxyResolvesNames bool) (*navguard.ValidatedTarget, error) {
	v := &navguard.Validator{TrustedResolveCIDRs: trustedResolveCIDRs, ProxyResolvesNames: proxyResolvesNames}
	return v.ValidateTarget(context.Background(), raw, allowExplicitInternal)
}

// proxyResolvesNames: names are resolved elsewhere, by a browser on another machine
// or by a proxy (Chrome resolves locally only for socks4), so a local lookup proves
// nothing. Any bypass list keeps the local check, rather than reimplementing Chrome's
// bypass matching.
func proxyResolvesNames(cfg *config.RuntimeConfig) bool {
	if cfg == nil {
		return false
	}
	if remoteBrowser(cfg.CDPAttachURL) || remoteBrowser(cfg.RemoteCDPURL) {
		return true
	}
	if cfg.Proxy.HasNoServer() || len(cfg.Proxy.BypassList) > 0 {
		return false
	}
	scheme, _, _, err := config.ParseProxyServer(cfg.Proxy.Server)
	return err == nil && scheme != "socks4"
}

// remoteBrowser reports whether a CDP URL points at a browser on another machine.
func remoteBrowser(cdpURL string) bool {
	u, err := url.Parse(strings.TrimSpace(cdpURL))
	return err == nil && u.Hostname() != "" && !netguard.IsLocalHost(u.Hostname())
}

func parseCIDRs(raw []string) []*net.IPNet {
	return navguard.ParseCIDRs(raw)
}

func buildNavigateTrustedProxyCIDRs(cfg *config.RuntimeConfig) []*net.IPNet {
	if cfg == nil {
		return nil
	}
	return navguard.BuildTrustedProxyCIDRs(cfg.TrustLoopbackProxy, cfg.TrustedProxyCIDRs)
}
