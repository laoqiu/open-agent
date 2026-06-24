package tunnel

import "github.com/laoqiu/open-agent/capability"

// registerPayload is the JSON body of a REGISTER frame. The internal client
// sends this to declare a remote capability and its planner metadata.
type registerPayload struct {
	Name          string                 `json:"name"`
	Description   string                 `json:"description"`
	Params        []capability.ParamSpec `json:"params"`
	RequiredRoles []string               `json:"required_roles"`
	SkipConfirm   bool                   `json:"skip_confirm"`
}

// responsePayload is the JSON body of a RESPONSE frame, mirroring capability.Result.
type responsePayload struct {
	Data     string `json:"data"`
	IsError  bool   `json:"is_error"`
	ErrorMsg string `json:"error_msg"`
}

// requisitionPayload is the JSON body of a REQUISITION frame sent to the client.
type requisitionPayload struct {
	Capability string         `json:"capability"`
	Params     map[string]any `json:"params"`
}

func (p responsePayload) toResult() capability.Result {
	return capability.Result{
		Data:     p.Data,
		IsError:  p.IsError,
		ErrorMsg: p.ErrorMsg,
	}
}
