package db

import (
	"reflect"
	"testing"
)

func TestPaginateSlice(t *testing.T) {
	in := []int{1, 2, 3, 4, 5}
	tests := []struct {
		name          string
		offset, limit int
		want          []int
	}{
		{"no offset no limit", 0, 0, []int{1, 2, 3, 4, 5}},
		{"offset only", 2, 0, []int{3, 4, 5}},
		{"offset and limit", 1, 2, []int{2, 3}},
		{"limit larger than rest", 3, 10, []int{4, 5}},
		{"negative offset clamps to 0", -5, 2, []int{1, 2}},
		{"offset past end clamps to empty", 99, 0, []int{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := paginateSlice(in, tt.offset, tt.limit)
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("paginateSlice(%v, %d, %d) = %v, want %v", in, tt.offset, tt.limit, got, tt.want)
			}
		})
	}
}
