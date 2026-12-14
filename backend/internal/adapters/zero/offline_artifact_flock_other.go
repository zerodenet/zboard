//go:build !unix

package zero

import (
	"context"
	"os"
	"sync"
)

var offlineArtifactLocalMu sync.Mutex

func lockOfflineArtifactFile(ctx context.Context, _ *os.File) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	offlineArtifactLocalMu.Lock()
	return offlineArtifactLocalMu.Unlock, nil
}
