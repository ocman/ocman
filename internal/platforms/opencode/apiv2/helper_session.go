package ocv2

import "strings"

// HelperSessionPrefix marks ocman's own temporary tool-free sessions. The
// marker is part of the ID, chosen by ocman at creation, so no title, prompt or
// model output can add or remove it. Events, status and database views drop
// these sessions where OpenCode data enters ocman, so nothing downstream can
// list, search, count, title or notify about one.
const HelperSessionPrefix = "ses_ocmhelper"

// IsHelperSession reports whether id is a temporary helper session.
func IsHelperSession(id string) bool { return strings.HasPrefix(id, HelperSessionPrefix) }
