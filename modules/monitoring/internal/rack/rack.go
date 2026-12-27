package rack

import (
	"sort"

	"homelab/rackview/internal/inventory"
	"homelab/rackview/internal/kuma"
)

type View struct {
	GeneratedAt        string         `json:"generatedAt"`
	Commit             string         `json:"commit"`
	InventoryAvailable bool           `json:"inventoryAvailable"`
	KumaAvailable      bool           `json:"kumaAvailable"`
	Hosts              []Host         `json:"hosts"`
	OtherMonitors      []kuma.Monitor `json:"otherMonitors"`
	Message            string         `json:"message,omitempty"`
}

type Host struct {
	ID       string    `json:"id"`
	Role     string    `json:"role"`
	Exposure string    `json:"exposure"`
	Managed  bool      `json:"managed"`
	Section  string    `json:"section"`
	Status   string    `json:"status"`
	Services []Service `json:"services"`
}

type Service struct {
	Name           string   `json:"name"`
	Status         string   `json:"status"`
	Monitor        string   `json:"monitor"`
	ResponseTimeMs *float64 `json:"responseTimeMs,omitempty"`
	Uptime1d       *float64 `json:"uptime1d,omitempty"`
}

const (
	sectionGateway   = "gateway"
	sectionUnmanaged = "unmanaged"
	sectionManaged   = "managed"
	sectionProxmox   = "proxmox"
)

func Unavailable(message string) View {
	return View{
		InventoryAvailable: false,
		KumaAvailable:      false,
		Hosts:              []Host{},
		OtherMonitors:      []kuma.Monitor{},
		Message:            message,
	}
}

// Build joins declared hosts with Kuma monitor statuses. Monitor names are the
// contract: host/<id> for a unit and host/<id>/<service> for a service light.
// Every declared host is a unit, including unmanaged hosts.
func Build(declared inventory.Declared, monitors []kuma.Monitor, kumaAvailable bool) View {
	monitorIndex := make(map[string]kuma.Monitor, len(monitors))
	for _, monitor := range monitors {
		monitorIndex[monitor.Name] = monitor
	}

	used := map[string]bool{}
	hosts := make([]Host, 0, len(declared.Hosts))

	for _, declaredHost := range declared.Hosts {
		services := make([]Service, 0, len(declaredHost.Services))
		serviceStatuses := make([]string, 0, len(declaredHost.Services))
		for _, serviceName := range declaredHost.Services {
			monitorName := "host/" + declaredHost.ID + "/" + serviceName
			service := Service{Name: serviceName, Status: kuma.StatusUnknown, Monitor: monitorName}
			if monitor, ok := monitorIndex[monitorName]; ok {
				service.Status = monitor.Status
				service.ResponseTimeMs = monitor.ResponseTimeMs
				service.Uptime1d = monitor.Uptime1d
				used[monitorName] = true
			}
			services = append(services, service)
			serviceStatuses = append(serviceStatuses, service.Status)
		}

		hostStatus := ""
		hostMonitorName := "host/" + declaredHost.ID
		if monitor, ok := monitorIndex[hostMonitorName]; ok {
			hostStatus = monitor.Status
			used[hostMonitorName] = true
		}
		if hostStatus == "" {
			hostStatus = worstStatus(serviceStatuses)
		}

		hosts = append(hosts, Host{
			ID:       declaredHost.ID,
			Role:     declaredHost.Role,
			Exposure: declaredHost.Exposure,
			Managed:  declaredHost.Managed,
			Section:  sectionFor(declaredHost),
			Status:   hostStatus,
			Services: services,
		})
	}

	sort.SliceStable(hosts, func(i, j int) bool {
		left, right := sectionRank(hosts[i].Section), sectionRank(hosts[j].Section)
		if left != right {
			return left < right
		}
		if hosts[i].Section == sectionManaged {
			roleLeft, roleRight := roleRank(hosts[i].Role), roleRank(hosts[j].Role)
			if roleLeft != roleRight {
				return roleLeft < roleRight
			}
		}
		return hosts[i].ID < hosts[j].ID
	})

	other := make([]kuma.Monitor, 0)
	for _, monitor := range monitors {
		if !used[monitor.Name] {
			other = append(other, monitor)
		}
	}

	return View{
		GeneratedAt:        declared.GeneratedAt,
		Commit:             declared.Commit,
		InventoryAvailable: true,
		KumaAvailable:      kumaAvailable,
		Hosts:              hosts,
		OtherMonitors:      other,
	}
}

func sectionFor(host inventory.Host) string {
	switch {
	case host.Role == "gateway":
		return sectionGateway
	case host.Role == "proxmox":
		return sectionProxmox
	case !host.Managed:
		return sectionUnmanaged
	default:
		return sectionManaged
	}
}

func worstStatus(statuses []string) string {
	worst := kuma.StatusUnknown
	worstRank := 0
	for _, status := range statuses {
		rank := statusRank(status)
		if rank > worstRank {
			worst = status
			worstRank = rank
		}
	}
	return worst
}

func statusRank(status string) int {
	switch status {
	case kuma.StatusDown:
		return 4
	case kuma.StatusPending:
		return 3
	case kuma.StatusMaintenance:
		return 2
	case kuma.StatusUp:
		return 1
	default:
		return 0
	}
}

func sectionRank(section string) int {
	switch section {
	case sectionGateway:
		return 0
	case sectionUnmanaged:
		return 1
	case sectionManaged:
		return 2
	case sectionProxmox:
		return 3
	default:
		return 4
	}
}

func roleRank(role string) int {
	switch role {
	case "dns":
		return 0
	case "backup":
		return 1
	case "admin":
		return 2
	case "docker":
		return 3
	default:
		return 4
	}
}
