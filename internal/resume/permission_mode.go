package resume

// KeepPermissionModeFlag is the `forgectl resume` flag that resumes a session
// in the permission mode its transcript last recorded instead of the launch
// posture's. A restart run types it into every pane it relaunches, so an
// update restart puts each session back in the mode it was in
// (cameronsjo/forgectl#1332).
const KeepPermissionModeFlag = "--keep-permission-mode"

// permissionModeRecord is the subset of a transcript line ReadModes
// reads. Claude Code writes the mode two ways (measured on 2.1.30x): a
// `{"type":"permission-mode","permissionMode":"…"}` record, and a top-level
// "permissionMode" field on each user prompt. Only the top level is decoded,
// so a "permissionMode" key nested in a message body or a tool's input is
// never taken for the session's own.
type permissionModeRecord struct {
	PermissionMode string `json:"permissionMode"`
	IsSidechain    bool   `json:"isSidechain"`
}
