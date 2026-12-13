package approvals

import (
	"context"
	"net/http"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
)

// PeerApprovalHook bridges human answers on peer_request approval cards
// (POST /api/v1/approvals/{approvalId}/answer) into CAP-BOT-ROOMS-02 peer_requests.
type PeerApprovalHook interface {
	OnApprovalAnswered(ctx context.Context, accountID, approvalID, answer, callerUserID string, callerIsAdmin bool) error
}

var (
	peerHookMu sync.RWMutex
	peerHook   PeerApprovalHook
)

// SetPeerApprovalHook registers the process-wide CAP-BOT-ROOMS-02 peer approval hook.
func SetPeerApprovalHook(hook PeerApprovalHook) {
	peerHookMu.Lock()
	defer peerHookMu.Unlock()
	peerHook = hook
}

func getPeerApprovalHook() PeerApprovalHook {
	peerHookMu.RLock()
	defer peerHookMu.RUnlock()
	return peerHook
}

func (h *Handler) tryAnswerPeerRequestApproval(
	ctx context.Context,
	principal enforcer.Principal,
	acctID string,
	rec approvalsstore.Approval,
	parsed parsedAnswer,
) (gen.AnswerApprovalResponseObject, bool) {
	if rec.Kind != "peer_request" {
		return nil, false
	}
	hook := getPeerApprovalHook()
	if hook == nil {
		return nil, false
	}
	isAdmin := false
	if h.enforcer != nil {
		if ok, err := h.enforcer.Enforce(ctx, principal.Subject, enforcer.DomainForAccount(acctID), "bot", "admin"); err == nil && ok {
			isAdmin = true
		}
	}
	if err := hook.OnApprovalAnswered(ctx, acctID, rec.ID, parsed.answer, principal.UserID, isAdmin); err != nil {
		return answerProblemResp(http.StatusForbidden,
			problemResp(ctx, http.StatusForbidden, httpx.CodeForbidden, err.Error()),
		), true
	}
	updated, err := h.repo.Get(ctx, rec.ID)
	if err != nil {
		updated = rec
		updated.Status = approvalsstore.ApprovalStatusAnswered
		ans := parsed.answer
		updated.Answer = &ans
	}
	body := toGenApproval(updated)
	return gen.AnswerApproval200JSONResponse{
		Body: body,
		Headers: gen.AnswerApproval200ResponseHeaders{
			XHugoVersion: strPtr(buildinfo.FullVersion()),
			XHugoCommit:  strPtr(buildinfo.ShortHash()),
		},
	}, true
}
