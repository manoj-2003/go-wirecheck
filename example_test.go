package wirecheck_test

import (
	"fmt"
	"log"

	"github.com/manoj-2003/go-wirecheck"
)

func Example() {
	old, err := wirecheck.Extract(wirecheck.Config{Dir: "testdata/example/old"})
	if err != nil {
		log.Fatal(err)
	}
	cur, err := wirecheck.Extract(wirecheck.Config{Dir: "testdata/example/new"})
	if err != nil {
		log.Fatal(err)
	}
	for _, c := range wirecheck.Diff(old, cur) {
		fmt.Println(c)
	}
	// Output:
	// breaking type-changed shop.Order.id: type changed from number(int) to string
	// potential omit-added shop.Order.coupon: field may now be omitted (omitempty)
	// info field-added shop.Order.notes: field "notes" was added
}
