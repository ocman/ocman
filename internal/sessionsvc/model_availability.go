package sessionsvc

import (
	"context"
	"errors"
	"strings"

	"github.com/ocman/ocman/internal/platforms"
)

// ModelAvailable checks the model against the catalog of the selected destination.
func (s *Service) ModelAvailable(ctx context.Context, platformID string, req platforms.DirectoryCatalogRequest, ref string) (bool, error) {
	catalog, _, err := s.DirectoryCatalog(ctx, platformID, req)
	if err != nil {
		return false, err
	}
	if catalog == nil || catalog.Models == nil {
		return false, errors.New("directory catalog has no model inventory")
	}
	_, model := platforms.SplitModel(ref)
	model, _, _ = strings.Cut(model, "#")
	for _, entry := range catalog.Models.Models {
		if entry.Provider+"/"+entry.Model == model && entry.IsAvailable {
			return true, nil
		}
	}
	return false, nil
}
