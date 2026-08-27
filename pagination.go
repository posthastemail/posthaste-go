// Keyset pagination.
//
// The API pages by cursor rather than by offset. Most lists take limit + before
// and answer {"data", "hasMore", "nextCursor"} or {"data", "nextCursor"}, where
// before is the id of the last row you received — which is what nextCursor hands
// you.
//
// # THE TWO TRAPS THIS FILE EXISTS TO CLOSE
//
// They are mirror images, which is why neither hasMore nor nextCursor alone is a
// correct stopping rule across the whole API:
//
//  1. `for cursor != ""` spins for ever on the lists whose cursor is derived
//     from the last row of the page and is set whenever the page has any rows at
//     all, including on the final one. A loop over it asks for the page after
//     the last, gets an empty page carrying the same cursor, and never finishes.
//     Nothing about it looks wrong in a log.
//
//  2. `if !page.HasMore { break }` stops after ONE page on /v1/domains,
//     /v1/webhooks, /v1/api-keys, /v1/billing/invoices and /v1/billing/history.
//     Those endpoints send no hasMore at all, so the field decodes to Go's zero
//     value — false — which looks exactly like "that was everything". This is
//     the failure that shipped on another client: an account with sixty invoices
//     got fifty of them and no indication that ten were missing.
//
// So the walker consults BOTH, and treats each as authoritative only where the
// server actually sends it: stop when hasMore is explicitly false, and stop when
// the cursor is absent or fails to advance. Every endpoint is covered by at
// least one of those, and no endpoint is stopped early by either.

package posthaste

import (
	"context"
	"iter"
	"net/url"
)

// DefaultMaxItems is the ceiling on every ListAll. See Collect for why there is
// a ceiling at all.
const DefaultMaxItems = 1000

// page is what every list endpoint answers, before the item type is known.
//
// HasMore is a *bool rather than a bool precisely because its absence is
// meaningful: a missing field must fall through to the cursor check, and a plain
// bool cannot tell "the server said false" from "the server said nothing".
type page[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"nextCursor"`
	HasMore    *bool   `json:"hasMore"`
}

// fetchPage asks for one page, with the cursor already applied.
type fetchPage[T any] func(ctx context.Context, cursor string) (*page[T], error)

// paginate walks every page and yields every item.
//
// The result is a range-over-func iterator, so an ordinary for loop reads the
// way a Go caller expects and only holds one page in memory at a time:
//
//	for message, err := range ph.Messages.All(ctx, nil) {
//	    if err != nil {
//	        return err
//	    }
//	    ...
//	}
//
// Breaking out of the loop stops fetching — there is no goroutine behind this,
// so nothing leaks when you leave early. A cancelled context ends the walk with
// its error rather than silently truncating the results, which is the
// distinction that matters: a caller must never mistake "we stopped" for "that
// was all of them".
//
// Belt and braces, because an infinite loop in someone's job runner is a bad way
// to learn about a contract change and a silent truncation is a worse one:
//
//   - stops when the server says hasMore: false, on the endpoints that say it;
//   - stops when a page comes back empty, because there is nothing to advance to;
//   - stops when there is no next cursor, which is how the endpoints without
//     hasMore signal the end;
//   - stops if the cursor does not MOVE, which is what a non-null terminal
//     cursor looks like from here.
func paginate[T any](ctx context.Context, start string, fetch fetchPage[T]) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		cursor := start
		seen := ""

		for {
			if err := ctx.Err(); err != nil {
				var zero T
				yield(zero, err)
				return
			}

			current, err := fetch(ctx, cursor)
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}

			for _, item := range current.Data {
				if !yield(item, nil) {
					return
				}
			}

			// Explicitly false, never "falsy": the endpoints that omit the field
			// must fall through to the cursor check rather than be stopped here.
			if current.HasMore != nil && !*current.HasMore {
				return
			}
			if len(current.Data) == 0 {
				return
			}

			next := ""
			if current.NextCursor != nil {
				next = *current.NextCursor
			}

			// Either way, the NEXT request must ask for something different from
			// the last one.
			if next == "" || next == seen {
				return
			}
			seen = next
			cursor = next
		}
	}
}

// Collect drains an auto-paginated stream into a slice.
//
// maxItems is not optional garnish. Draining an unbounded list into memory is
// how a helper like this turns into an incident on the one account that has four
// million messages, so there is a ceiling and the caller chooses it. Pass
// DefaultMaxItems if you have no opinion.
//
// The first error stops the walk and is returned alongside the items gathered
// before it, so a partial read is visibly partial rather than quietly short.
func Collect[T any](seq iter.Seq2[T, error], maxItems int) ([]T, error) {
	var out []T
	if maxItems <= 0 {
		return out, nil
	}
	for item, err := range seq {
		if err != nil {
			return out, err
		}
		out = append(out, item)
		if len(out) >= maxItems {
			break
		}
	}
	return out, nil
}

// cursorQuery clones a base query and sets the cursor parameter, or removes it
// when there is no cursor yet.
//
// The parameter is `before` on every list except /v1/billing/history, which
// reads FORWARD from a sequence number in `after`.
func cursorQuery(base url.Values, param, cursor string) url.Values {
	q := make(url.Values, len(base)+1)
	for key, values := range base {
		q[key] = append([]string(nil), values...)
	}
	if cursor == "" {
		q.Del(param)
	} else {
		q.Set(param, cursor)
	}
	return q
}
