package rack

import (
	"sort"

	"homelab/monitoring/internal/inventory"
	"homelab/monitoring/internal/kuma"
)

type View struct {
	GeneratedAt        string         `json:"generatedAt"`
	Commit             string         `json:"commit"`
	InventoryAvailable bool           `json:"inventoryAvailable"`
	KumaAvailable      bool           `json:"kumaAvailable"`
	Hosts              []Host         `json:"hosts"`
	External           []ExternalHost `json:"external"`
	OtherMonitors      []kuma.Monitor `json:"otherMonitors"`
	Message            string         `json:"message,omitempty"`
}

type Host struct {
	ID       string    `json:"id"`
	Role     string    `json:"role"`
	Exposure string    `json:"exposure"`
	Status   string    `json:"status"`
	Services []Service `json:"services"`
}

type ExternalHost struct {
	ID       string   `json:"id"`
	Role     string   `json:"role"`
	Exposure string   `json:"exposure"`
	Services []string `json:"services"`
}

type Service struct {
	Name           string   `json:"name"`
	Status         string   `json:"status"`
	Monitor        string   `json:"monitor"`
	ResponseTimeMs *float64 `json:"responseTimeMs,omitempty"`
	Uptime1d       *float64 `json:"uptime1d,omitempty"`
}

func Unavailable(message string) View {
	return View{
		InventoryAvailable: false,
		KumaAvailable:      false,
		Hosts:              []Host{},
		External:           []ExternalHost{},
		OtherMonitors:      []kuma.Monitor{},
		Message:            message,
	}
}

// Build joins declared hosts with Kuma monitor statuses. Monitor names are the
// contract: host/<id> for a unit and host/<id>/<service> for a service light.
func Build(declared inventory.Declared, monitors []kuma.Monitor, kumaAvailable bool) View {
	monitorIndex := make(map[string]kuma.Monitor, len(monitors))
	for _, monitor := range monitors {
		monitorIndex[monitor.Name] = monitor
	}

	used := map[string]bool{}
	hosts := make([]Host, 0, len(declared.Hosts))
	external := make([]ExternalHost, 0)

	for _, declaredHost := range declared.Hosts {
		if !declaredHost.Managed {
			external = append(external, ExternalHost{
				ID:       declaredHost.ID,
				Role:     declaredHost.Role,
				Exposure: declaredHost.Exposure,
				Services: declaredHost.Services,
			})
			continue
		}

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
			Status:   hostStatus,
			Services: services,
		})
	}

	sort.SliceStable(hosts, func(i, j int) bool {
		left, right := roleRank(hosts[i].Role), roleRank(hosts[j].Role)
		if left != right {
			return left < right
		}
		return hosts[i].ID < hosts[j].ID
	})
	sort.SliceStable(external, func(i, j int) bool { return external[i].ID < external[j].ID })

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
		External:           external,
		OtherMonitors:      other,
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

func roleRank(role string) int {
	switch role {
	case "gateway":
		return 0
	case "proxmox":
		return 1
	case "dns":
		return 2
	case "backup":
		return 3
	case "admin":
		return 4
	case "docker":
		return 5
	default:
		return 6
	}
}
