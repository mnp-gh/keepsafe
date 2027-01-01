package files

import (
	"context"

	"obsignet/internal/staging"
)

func (files *Files) store(ctx context.Context, version staging.Version) error {
	return storer{files}.store(ctx, version)
}
