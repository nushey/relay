package app

import (
	"maps"
	"slices"
)

func (a *app) modelList() []string {
	if a.coord == nil {
		return nil
	}
	var list []string
	for _, name := range slices.Sorted(maps.Keys(a.coord.Models())) {
		for _, model := range a.coord.Models()[name] {
			list = append(list, name+"/"+model)
		}
	}
	return list
}

func (a *app) publishModels() {
	if a.coord == nil {
		return
	}
	a.ui.SetModels(a.modelList())
}
