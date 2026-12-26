package remoteworker

import (
	"time"
)

// SetTerminationStopTimeout overrides the amount of time a terminating
// Client waits for an abandoned action to finish, so that tests don't
// need to wait for the default.
func SetTerminationStopTimeout(c *Client, d time.Duration) {
	c.terminationStopTimeout = d
}
