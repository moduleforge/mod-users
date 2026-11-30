package auth

import (
	"net/http"

	"github.com/moduleforge/core-api/apiresp"
)

// Host modes answered by GET /v1/auth/host.
const (
	hostModeLocal  = "local"
	hostModeRemote = "remote"
)

// hostResponse is the body of GET /v1/auth/host. The remote members are
// present only in remote mode.
type hostResponse struct {
	Mode         string `json:"mode"`
	APIBaseURL   string `json:"api_base_url,omitempty"`
	AuthorizeURL string `json:"authorize_url,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
}

// Host handles GET /v1/auth/host, the public discovery of the authorization
// host. A deployment that is its own host answers {"mode":"local"}; a client
// app answers {"mode":"remote","api_base_url":...,"authorize_url":...,
// "client_id":...} from its configuration. The answer is never cached.
func (h *Handler) Host(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.remote == nil {
		apiresp.WriteJSON(w, http.StatusOK, hostResponse{Mode: hostModeLocal})
		return
	}
	apiresp.WriteJSON(w, http.StatusOK, hostResponse{
		Mode:         hostModeRemote,
		APIBaseURL:   h.remote.APIBaseURL,
		AuthorizeURL: h.remote.AuthorizeURL,
		ClientID:     h.remote.ClientID,
	})
}
