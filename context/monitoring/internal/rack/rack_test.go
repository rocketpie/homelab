package rack

import (
	"testing"

	"homelab/rackview/internal/inventory"
	"homelab/rackview/internal/kuma"
)

func TestBuildOrdersSectionsAndJoinsUnmanagedMonitors(t *testing.T) {
	declared := inventory.Declared{
		SchemaVersion: 2,
		Hosts: []inventory.Host{
			{ID: "n5", Role: "proxmox", Managed: true},
			{ID: "james", Role: "unmanaged", Managed: false, Services: []string{"grafana"}},
			{ID: "gateway1", Role: "gateway", Managed: true},
			{ID: "dockerhost2", Role: "docker", Managed: true},
			{ID: "netcontroller1", Role: "dns", Managed: true},
			{ID: "n2", Role: "proxmox", Managed: true},
			{ID: "backup2", Role: "unmanaged", Managed: false},
		},
	}
	monitors := []kuma.Monitor{
		{Name: "host/james/grafana", Status: kuma.StatusUp},
	}

	view := Build(declared, monitors, true)
	if !view.InventoryAvailable || !view.KumaAvailable {
		t.Fatalf("unexpected availability: %+v", view)
	}

	want := []string{"gateway1", "backup2", "james", "netcontroller1", "dockerhost2", "n2", "n5"}
	if len(view.Hosts) != len(want) {
		t.Fatalf("got %d hosts, want %d: %+v", len(view.Hosts), len(want), view.Hosts)
	}
	for index, id := range want {
		if view.Hosts[index].ID != id {
			t.Fatalf("host %d = %q, want %q", index, view.Hosts[index].ID, id)
		}
	}

	sections := []string{"gateway", "unmanaged", "unmanaged", "managed", "managed", "proxmox", "proxmox"}
	for index, section := range sections {
		if view.Hosts[index].Section != section {
			t.Fatalf("host %q section = %q, want %q", view.Hosts[index].ID, view.Hosts[index].Section, section)
		}
	}

	james := view.Hosts[2]
	if james.Managed {
		t.Fatalf("james should be unmanaged: %+v", james)
	}
	if james.Status != kuma.StatusUp {
		t.Fatalf("james status = %q, want up", james.Status)
	}
	if len(james.Services) != 1 || james.Services[0].Status != kuma.StatusUp {
		t.Fatalf("james services: %+v", james.Services)
	}
	if len(view.OtherMonitors) != 0 {
		t.Fatalf("unexpected other monitors: %+v", view.OtherMonitors)
	}
}
