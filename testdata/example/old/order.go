package shop

type Order struct {
	ID     int     `json:"id"`
	Total  float64 `json:"total"`
	Coupon string  `json:"coupon"`
}
