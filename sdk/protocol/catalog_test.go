package protocol

import (
	"testing"
)

func catalogDescription() Description {
	return Description{
		ID: "org.example.catalog", Name: "Catalog", Version: "1", Protocol: Version{Major: 1},
		Scope: ScopeOwner, MaxConcurrency: 1, WantsCatalog: true,
		Settings: []Setting{{Key: CatalogProjectSetting, Label: "Project", Type: "string", Required: true}},
	}
}

func TestCatalogDeclarationContract(t *testing.T) {
	if err := catalogDescription().Validate(); err != nil {
		t.Fatalf("rejected conforming description: %v", err)
	}
	for name, mutate := range map[string]func(*Description){
		"missing project": func(d *Description) { d.Settings = nil },
		"optional project": func(d *Description) {
			d.Settings = []Setting{{Key: CatalogProjectSetting, Label: "Project", Type: "string"}}
		},
		"secret project": func(d *Description) {
			d.Settings = []Setting{{Key: CatalogProjectSetting, Label: "Project", Type: "string", Required: true, Secret: true}}
		},
		"numeric project": func(d *Description) {
			d.Settings = []Setting{{Key: CatalogProjectSetting, Label: "Project", Type: "integer", Required: true}}
		},
		"list project": func(d *Description) {
			d.Settings = []Setting{{Key: CatalogProjectSetting, Label: "Project", Type: "string", Required: true, List: true}}
		},
		"reserved catalog key": func(d *Description) {
			d.Settings = append(d.Settings, Setting{Key: CatalogLaunchKey, Label: "Catalog", Type: "string"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := catalogDescription()
			mutate(&d)
			if d.Validate() == nil {
				t.Fatal("accepted")
			}
		})
	}
	// A plugin without the opt-in is unconstrained: neither the project trio
	// nor the catalog key mean anything to it.
	unconstrained := catalogDescription()
	unconstrained.WantsCatalog = false
	unconstrained.Settings = []Setting{{Key: CatalogLaunchKey, Label: "Catalog", Type: "string"}}
	if err := unconstrained.Validate(); err != nil {
		t.Fatalf("opted-out plugin rejected: %v", err)
	}
}
