package core

import "context"

// SetAlert raises one of the alerts shown at the top of every page, or
// clears it with an empty message. For parts outside the engine, such as the
// link with Frontarr.
func (e *Engine) SetAlert(ctx context.Context, kind, msg string) { e.setAlert(ctx, kind, msg) }
