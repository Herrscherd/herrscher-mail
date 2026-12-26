package gmail

import "context"

const pathSendAs = "/settings/sendAs"

type SendAs struct {
	Address      string `json:"sendAsEmail"`
	DisplayName  string `json:"displayName"`
	Primary      bool   `json:"isPrimary"`
	Default      bool   `json:"isDefault"`
	Verification string `json:"verificationStatus"`
}

func (c *Client) SendAs(ctx context.Context) ([]SendAs, error) {
	var answer struct {
		SendAs []SendAs `json:"sendAs"`
	}
	if err := c.get(ctx, pathSendAs, nil, &answer); err != nil {
		return nil, err
	}
	return answer.SendAs, nil
}
