package shop

type Order struct {
	ID     string  `json:"id"`
	Total  float64 `json:"total"`
	Coupon string  `json:"coupon,omitempty"`
	Notes  string  `json:"notes,omitempty"`
}
