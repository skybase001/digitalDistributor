package g2bulk

import "context"

func (c *Client) Order(ctx context.Context, id string) (Order, error) {
	if !uid.MatchString(id) {
		return Order{}, ErrInvalid
	}
	var r struct {
		Success bool
		Order   Order
	}
	if err := c.read(ctx, "/orders/"+id, &r, &r.Success); err != nil {
		return Order{}, err
	}
	if r.Order.UID != id || r.Order.Total == nil || !r.Order.Total.IsPositive() {
		return Order{}, ErrResponse
	}
	return r.Order, nil
}
