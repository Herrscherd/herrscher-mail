package gmail

import (
	"context"
	"net/url"
	"strconv"
)

// SearchIDs returns the identifiers of at most limit messages matching a Gmail query.
func (c *Client) SearchIDs(ctx context.Context, criteria string, limit int) ([]string, error) {
	var ids []string
	pageToken := ""
	for len(ids) < limit {
		query := url.Values{"q": {criteria}, paramMaxResults: {strconv.Itoa(min(limit-len(ids), pageSize))}}
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		var page idPage
		if err := c.get(ctx, "/messages", query, &page); err != nil {
			return nil, err
		}
		ids = append(ids, page.identifiers()...)
		if page.NextPageToken == "" {
			break
		}
		pageToken = page.NextPageToken
	}
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}
