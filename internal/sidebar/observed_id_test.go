package sidebar

import "fmt"

// observedID is the Ocman ID the fixtures bind to native session native-n.
// Observations are keyed by Ocman ID, never by the native reference.
func observedID(n int) string { return fmt.Sprintf("ocm_%08d-0000-0000-0000-%012d", n, n) }
