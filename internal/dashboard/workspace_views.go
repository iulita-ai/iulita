package dashboard

import (
	"context"
	"sync"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/auth"
)

type workspaceViewCommand struct {
	Type         string `json:"type"`
	Conversation string `json:"conversation"`
	Generation   uint64 `json:"generation"`
	Request      string `json:"request"`
	Cursor       string `json:"cursor"`
	activation   uint64
}

type workspaceView struct {
	Owner, Session, Conversation string
	Generation                   uint64
	private                      chan<- workspacePrivateFrame
	issued                       map[string]struct{}
	live                         func() bool
}

type workspaceViews struct {
	mu     sync.Mutex
	active map[string]workspaceView
}

func (v *workspaceViews) close(proof string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.active, proof)
}

func (w workspaceAPI) bindView(ctx context.Context, ticket workspaceTicket, hook *string, command workspaceViewCommand, private chan<- workspacePrivateFrame, live func() bool) {
	w.server.workspaceViews.close(*hook)
	*hook = ""
	if command.Type != "view" || !live() || !w.streamAuthorized(ctx, ticket) {
		return
	}
	chat, err := w.service.Repo.Get(ctx, ticket.owner, command.Conversation)
	if err != nil || chat.Generation != command.Generation {
		return
	}
	views := &w.server.workspaceViews
	views.mu.Lock()
	defer views.mu.Unlock()
	if views.active == nil {
		views.active = make(map[string]workspaceView)
	}
	*hook = uuid.NewString()
	views.active[*hook] = workspaceView{Owner: ticket.owner, Session: ticket.session, Conversation: chat.ID, Generation: chat.Generation, private: private, issued: make(map[string]struct{}), live: live}
}

func (v *workspaceViews) permits(claims *auth.Claims, proof, conversation string, generation uint64) bool {
	return claims != nil && v.permitsIDs(claims.UserID, claims.SessionID, proof, conversation, generation)
}

func (v *workspaceViews) permitsIDs(owner, session, proof, conversation string, generation uint64) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	view, ok := v.active[proof]
	return ok && view.Owner == owner && view.Session == session && view.Conversation == conversation && view.Generation == generation && (view.live == nil || view.live())
}

func (v *workspaceViews) deliverPrivate(claims *auth.Claims, proof, conversation string, generation uint64, frame workspacePrivateFrame) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	view, ok := v.active[proof]
	if !ok || claims == nil || view.Owner != claims.UserID || view.Session != claims.SessionID ||
		view.Conversation != conversation || view.Generation != generation || view.private == nil || (view.live != nil && !view.live()) {
		return false
	}
	if _, repeated := view.issued[frame.Execution]; repeated {
		return false
	}
	if len(view.issued) >= 32 {
		return false
	}
	frame.Type, frame.Proof, frame.Conversation, frame.Generation = "private_result", proof, conversation, generation
	select {
	case view.private <- frame:
		view.issued[frame.Execution] = struct{}{}
		return true
	default:
		return false
	}
}
