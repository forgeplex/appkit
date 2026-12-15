package reusable

import (
	"context"
	"example.test/contracts/sample"
	"github.com/forgeplex/appkit/apperr"
)

type Store interface {
	Insert(context.Context, string, string) (string, error)
	Read(context.Context, string) (string, error)
}
type Service struct{ Store Store }

var _ sample.Service = Service{}

func (s Service) CreateItem(ctx context.Context, in sample.CreateItemRequest) (sample.CreateItemReply, error) {
	title, err := s.Store.Insert(ctx, in.Key, in.Title)
	if err == nil && title != in.Title {
		return sample.CreateItemReply{}, apperr.Conflict("different title")
	}
	return sample.CreateItemReply{Title: title}, err
}
func (s Service) GetItem(ctx context.Context, in sample.GetItemRequest) (sample.GetItemReply, error) {
	title, err := s.Store.Read(ctx, in.Key)
	return sample.GetItemReply{Title: title}, err
}
