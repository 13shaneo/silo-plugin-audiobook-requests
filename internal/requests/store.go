package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"slices"
)

// State is the storage Silo gives a plugin. Update runs change on a key's
// value and writes the result only if nobody else wrote the key in between.
// It can run change more than once.
type State interface {
	Read(ctx context.Context, key string) (value []byte, found bool, err error)
	Update(ctx context.Context, key string, change func(current []byte, found bool) ([]byte, error)) error
}

// Silo allows 256 KiB a key. Requests are spread over shards by Audible ID,
// which leaves room for a few thousand and makes "one request per book" part
// of a single atomic write.
const shards = 16

type store struct{ state State }

func shardOf(asin string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(asin))
	return fmt.Sprintf("requests/%02d", h.Sum32()%shards)
}

func decode(value []byte, found bool) (map[string]*Request, error) {
	records := map[string]*Request{}
	if !found || len(value) == 0 {
		return records, nil
	}
	if err := json.Unmarshal(value, &records); err != nil {
		return nil, fmt.Errorf("read stored requests: %w", err)
	}
	return records, nil
}

func (s store) all(ctx context.Context) ([]*Request, error) {
	var out []*Request
	for i := range shards {
		value, found, err := s.state.Read(ctx, fmt.Sprintf("requests/%02d", i))
		if err != nil {
			return nil, err
		}
		records, err := decode(value, found)
		if err != nil {
			return nil, err
		}
		out = slices.AppendSeq(out, maps.Values(records))
	}
	slices.SortFunc(out, func(a, b *Request) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

var errUnchanged = errors.New("unchanged")

// update changes one request. change gets nil when there is none, and returns
// the request to store, or nil to delete it. When it fails, nothing is written.
func (s store) update(ctx context.Context, asin string, change func(*Request) (*Request, error)) (*Request, error) {
	var result *Request
	err := s.state.Update(ctx, shardOf(asin), func(current []byte, found bool) ([]byte, error) {
		records, err := decode(current, found)
		if err != nil {
			return nil, err
		}
		if result, err = change(records[asin]); err != nil {
			return nil, err
		}
		if result == nil {
			delete(records, asin)
		} else {
			records[asin] = result
		}
		return json.Marshal(records)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
