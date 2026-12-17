package space

import (
	"encoding/json"
	"fmt"
	"math"
)

// Graph 是发布快照的只读内存表示（架构 7.2 / MAP-009 原子切换）。
type Graph struct {
	MapID        string     `json:"mapId"`
	MapCode      string     `json:"mapCode"`
	Version      int        `json:"version"`
	DraftVersion int64      `json:"draftVersion,omitempty"`
	UpdatedAt    string     `json:"updatedAt,omitempty"`
	Stats        *Stats     `json:"stats,omitempty"`
	Floors       []Floor    `json:"floors"`
	Areas        []Area     `json:"areas"`
	Stations     []Station  `json:"stations"`
	Edges        []Edge     `json:"edges"`
	Locations    []Location `json:"locations"`
	Elevators    []Elevator `json:"elevators"`

	stationIdx map[string]*Station
	edgeIdx    map[string]*Edge
	adj        map[string][]*Edge
}

type Floor struct {
	FloorID int     `json:"floorId"`
	Name    string  `json:"name"`
	ZIndex  int     `json:"zIndex"`
	OriginX float64 `json:"originX"`
	OriginY float64 `json:"originY"`
}

type Area struct {
	AreaID              string      `json:"areaId"`
	FloorID             int         `json:"floorId"`
	Name                string      `json:"name"`
	ParentAreaID        string      `json:"parentAreaId"`
	Boundary            [][]float64 `json:"boundary"`
	Capacity            int         `json:"capacity"`
	State               string      `json:"state"`
	StateReason         string      `json:"stateReason"`
	StateChangedAt      string      `json:"stateChangedAt"`
	StateChangedBy      string      `json:"stateChangedBy"`
	AllowedVehicleTypes []string    `json:"allowedVehicleTypes"`
}

type Station struct {
	StationID  string         `json:"stationId"`
	FloorID    int            `json:"floorId"`
	AreaID     string         `json:"areaId"`
	Type       string         `json:"type"`
	X          float64        `json:"x"`
	Y          float64        `json:"y"`
	Yaw        float64        `json:"yaw"`
	ElevatorID string         `json:"elevatorId"`
	LocationID string         `json:"locationId,omitempty"`
	Attrs      map[string]any `json:"attrs"`
}

type Edge struct {
	EdgeID              string             `json:"edgeId"`
	FromStation         string             `json:"fromStation"`
	ToStation           string             `json:"toStation"`
	Direction           string             `json:"direction"`
	LengthM             float64            `json:"lengthM"`
	MaxSpeed            float64            `json:"maxSpeed"`
	RoadClass           string             `json:"roadClass"`
	CostWeight          float64            `json:"costWeight"`
	AllowedVehicleTypes []string           `json:"allowedVehicleTypes"`
	SpeedByType         map[string]float64 `json:"speedByType"`
	Attrs               map[string]any     `json:"attrs"`
}

type Location struct {
	LocationID string `json:"locationId"`
	StationID  string `json:"stationId"`
	AreaID     string `json:"areaId"`
	FloorID    int    `json:"floorId"`
	Status     string `json:"status"`
	LockReason string `json:"lockReason"`
	Version    int64  `json:"version"`
	UpdatedAt  string `json:"updatedAt"`
}

type Elevator struct {
	ID             string            `json:"id"`
	Code           string            `json:"code"`
	ServedFloors   []int             `json:"servedFloors"`
	Capacity       int               `json:"capacity"`
	CurrentFloor   int               `json:"currentFloor"`
	DoorState      string            `json:"doorState"`
	Direction      string            `json:"direction"`
	State          string            `json:"state"`
	CommState      string            `json:"commState"`
	Phase          string            `json:"phase"`
	TimeoutConfig  map[string]int    `json:"timeoutConfig"`
	HallStation    string            `json:"hallStation"`
	InsideStation  string            `json:"insideStation"`
	HallStations   map[string]string `json:"hallStations"`
	InsideStations map[string]string `json:"insideStations"`
}

// Stats 供地图列表与发布结果使用。
type Stats struct {
	FloorCount       int `json:"floorCount"`
	StationCount     int `json:"stationCount"`
	EdgeCount        int `json:"edgeCount"`
	AreaCount        int `json:"areaCount"`
	LocationCount    int `json:"locationCount"`
	MainLengthM      int `json:"mainLengthM"`
	BranchLengthM    int `json:"branchLengthM"`
	MainStationCount int `json:"mainStationCount"`
}

func Build(g *Graph) *Graph {
	g.stationIdx = make(map[string]*Station, len(g.Stations))
	g.edgeIdx = make(map[string]*Edge, len(g.Edges))
	g.adj = make(map[string][]*Edge, len(g.Stations))
	for i := range g.Stations {
		s := &g.Stations[i]
		g.stationIdx[s.StationID] = s
		g.adj[s.StationID] = nil
	}
	for i := range g.Edges {
		e := &g.Edges[i]
		g.edgeIdx[e.EdgeID] = e
		g.adj[e.FromStation] = append(g.adj[e.FromStation], e)
		if e.Direction == "bidirectional" {
			rev := *e
			rev.FromStation, rev.ToStation = e.ToStation, e.FromStation
			g.adj[e.ToStation] = append(g.adj[e.ToStation], &rev)
		}
	}
	return g
}

// ParseSnapshot 解析 map_version.snapshot（JSONB）。
func ParseSnapshot(raw []byte, mapID, mapCode string, version int) (*Graph, error) {
	var g Graph
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, fmt.Errorf("解析地图快照失败: %w", err)
	}
	g.MapID = mapID
	if mapCode != "" {
		g.MapCode = mapCode
	}
	g.Version = version
	return Build(&g), nil
}

func (g *Graph) Station(id string) (*Station, bool) {
	s, ok := g.stationIdx[id]
	return s, ok
}

func (g *Graph) Edge(id string) (*Edge, bool) {
	e, ok := g.edgeIdx[id]
	return e, ok
}

func (g *Graph) Adjacent(id string) []*Edge { return g.adj[id] }

func (g *Graph) Area(id string, floor int) (*Area, bool) {
	for i := range g.Areas {
		if g.Areas[i].AreaID == id && (floor == 0 || g.Areas[i].FloorID == floor) {
			return &g.Areas[i], true
		}
	}
	return nil, false
}

func (g *Graph) LocationByStation(stationID string) (*Location, bool) {
	for i := range g.Locations {
		if g.Locations[i].StationID == stationID {
			return &g.Locations[i], true
		}
	}
	return nil, false
}

func (g *Graph) ElevatorByID(id string) (*Elevator, bool) {
	for i := range g.Elevators {
		if g.Elevators[i].ID == id {
			return &g.Elevators[i], true
		}
	}
	return nil, false
}

func (g *Graph) ComputeStats() Stats {
	st := Stats{FloorCount: len(g.Floors), StationCount: len(g.Stations), EdgeCount: len(g.Edges),
		AreaCount: len(g.Areas), LocationCount: len(g.Locations)}
	mainSet := map[string]struct{}{}
	for _, e := range g.Edges {
		if e.RoadClass == "main" {
			st.MainLengthM += int(math.Round(e.LengthM))
			mainSet[e.FromStation] = struct{}{}
			mainSet[e.ToStation] = struct{}{}
		} else {
			st.BranchLengthM += int(math.Round(e.LengthM))
		}
	}
	st.MainStationCount = len(mainSet)
	return st
}

// Clone 返回可编辑副本（草稿 API 使用）。
func (g *Graph) Clone() *Graph {
	cp := *g
	cp.Floors = append([]Floor(nil), g.Floors...)
	cp.Areas = append([]Area(nil), g.Areas...)
	cp.Stations = append([]Station(nil), g.Stations...)
	cp.Edges = append([]Edge(nil), g.Edges...)
	cp.Locations = append([]Location(nil), g.Locations...)
	cp.Elevators = append([]Elevator(nil), g.Elevators...)
	return &cp
}
