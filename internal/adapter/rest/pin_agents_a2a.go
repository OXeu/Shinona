package rest

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/OXeu/shinona/internal/adapter/a2a"
	"github.com/OXeu/shinona/internal/auth"
	"github.com/OXeu/shinona/internal/pinagent"
)

func (r *handler) registerA2ARoutes(api *gin.RouterGroup) {
	api.POST("/pin-agents/:id/a2a/rotate-token", endpoint(http.StatusOK, false, r.rotatePinAgentToken))
	api.GET("/pin-agents/:id/a2a/targets", endpoint(http.StatusOK, false, r.pinAgentTargets))
	api.PUT("/pin-agents/:id/a2a/targets/:targetId", endpoint(http.StatusOK, true, r.setPinAgentTarget))
	api.GET("/a2a/peers", read(r.listA2APeers))
	api.POST("/a2a/peers", endpoint(http.StatusCreated, true, r.addA2APeer))
	api.PATCH("/a2a/peers/:peerId", endpoint(http.StatusOK, true, r.updateA2APeer))
	api.DELETE("/a2a/peers/:peerId", command(false, r.deleteA2APeer))
}

type a2aTokenResponse struct {
	A2AToken    string `json:"a2aToken"`
	CardURL     string `json:"cardUrl"`
	EndpointURL string `json:"endpointUrl"`
}

func (r *handler) rotatePinAgentToken(ctx context.Context, args resourceID) (a2aTokenResponse, error) {
	raw, hash := pinagent.GenerateToken("a2a_")
	agent, err := r.pinAgents.Agents.Store.RotatePinAgentA2AToken(ctx, auth.CurrentUser(ctx).ID, args.ID, hash)
	if err != nil {
		return a2aTokenResponse{}, r.apiError(err)
	}
	cardURL, endpointURL := r.pinAgents.A2A.AccessURLs(agent.ID)
	return a2aTokenResponse{A2AToken: raw, CardURL: cardURL, EndpointURL: endpointURL}, nil
}

type a2aTargetsResponse struct {
	Targets []a2a.Target `json:"targets"`
}

func (r *handler) pinAgentTargets(ctx context.Context, args resourceID) (a2aTargetsResponse, error) {
	targets, err := r.pinAgents.A2A.ListTargets(ctx, auth.CurrentUser(ctx).ID, args.ID)
	return a2aTargetsResponse{Targets: nonNilSlice(targets)}, r.apiError(err)
}

func (r *handler) setPinAgentTarget(ctx context.Context, args struct {
	resourceID
	TargetID string `uri:"targetId" json:"-"`
	Enabled  *bool  `json:"enabled"`
}) (a2aTargetsResponse, error) {
	if args.Enabled == nil {
		return a2aTargetsResponse{}, r.apiError(pinagent.ErrInvalid)
	}
	owner := auth.CurrentUser(ctx).ID
	if err := r.pinAgents.A2A.SetTargetAgent(ctx, owner, args.ID, args.TargetID, *args.Enabled); err != nil {
		return a2aTargetsResponse{}, r.apiError(err)
	}
	return r.pinAgentTargets(ctx, args.resourceID)
}

type a2aPeersResponse struct {
	Peers []pinagent.A2APeer `json:"peers"`
}

type a2aPeerResponse struct {
	Peer pinagent.A2APeer `json:"peer"`
}

type a2aPeerID struct {
	PeerID string `uri:"peerId" json:"-"`
}

func (r *handler) listA2APeers(ctx context.Context) (a2aPeersResponse, error) {
	peers, err := r.pinAgents.A2A.ListPeers(ctx, auth.CurrentUser(ctx).ID)
	return a2aPeersResponse{Peers: nonNilSlice(peers)}, r.apiError(err)
}

func (r *handler) addA2APeer(ctx context.Context, args struct {
	CardURL   string `json:"cardUrl"`
	AuthToken string `json:"authToken"`
	Name      string `json:"name"`
}) (a2aPeerResponse, error) {
	peer, err := r.pinAgents.A2A.AddPeerFromCardURL(ctx, auth.CurrentUser(ctx).ID, args.CardURL, args.AuthToken, args.Name)
	return a2aPeerResponse{Peer: peer}, r.apiError(err)
}

func (r *handler) updateA2APeer(ctx context.Context, args struct {
	a2aPeerID
	Name      *string `json:"name"`
	Enabled   *bool   `json:"enabled"`
	AuthToken *string `json:"authToken"`
	Refresh   bool    `json:"refresh"`
}) (a2aPeerResponse, error) {
	peer, err := r.pinAgents.A2A.UpdatePeer(ctx, auth.CurrentUser(ctx).ID, args.PeerID, args.Name, args.Enabled, args.AuthToken, args.Refresh)
	return a2aPeerResponse{Peer: peer}, r.apiError(err)
}

func (r *handler) deleteA2APeer(ctx context.Context, args a2aPeerID) error {
	return r.apiError(r.pinAgents.A2A.DeletePeer(ctx, auth.CurrentUser(ctx).ID, args.PeerID))
}
