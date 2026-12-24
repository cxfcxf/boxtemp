package main

import "time"

// State is the whole status as the service serves it and the screen shows it.
type State struct {
	Version string             `json:"version"`
	Host    string             `json:"host"`
	Now     time.Time          `json:"now"`
	Fan     *FanState          `json:"fan,omitempty"`
	Curves  map[string]Curve   `json:"curves"`
	BMC     map[string]float64 `json:"bmc"`
	Alarms  []string           `json:"alarms,omitempty"` // sensors past a limit of the board
	BMCTime time.Time          `json:"bmc_time"`
	GPUs    []GPU              `json:"gpus"`
	GPUTime time.Time          `json:"gpu_time"`
	System  System             `json:"system"`
	History History            `json:"history"`

	Inlet    string   `json:"inlet_sensor"`
	DIMMs    []DIMM   `json:"dimms"`
	CaseFans []string `json:"case_fans"`
	CPUFan   string   `json:"cpu_fan"`

	FanInfo map[string]FanInfo `json:"fan_info,omitempty"`
}

type FanState struct {
	State     string             `json:"state"`
	WatchOnly bool               `json:"watch_only"`
	Driver    string             `json:"driver"`
	Duty      int                `json:"duty"`
	Target    int                `json:"target"`
	CPUDuty   int                `json:"cpu_duty"`
	MinDuty   int                `json:"min_duty"`
	Temps     map[string]float64 `json:"temps"`
	Time      time.Time          `json:"time"`
	SetError  string             `json:"set_error,omitempty"`
}

type DIMM struct {
	Slot string  `json:"slot"`
	Temp float64 `json:"temp"`
}

// GPU uses pointers where nvidia-smi may answer "[N/A]".
type GPU struct {
	Name     string   `json:"name"`
	PState   string   `json:"pstate"`
	Temp     *float64 `json:"temp"`
	Watts    *float64 `json:"watts"`
	Limit    *float64 `json:"limit"`
	Use      *float64 `json:"use"`
	MemUsed  *float64 `json:"mem_used"` // MiB
	MemTotal *float64 `json:"mem_total"`
	Fan      *float64 `json:"fan"`
	ClockSM  *float64 `json:"clock_sm"`
	ClockMem *float64 `json:"clock_mem"`
	Gen      *float64 `json:"pcie_gen"`
	Lanes    *float64 `json:"pcie_lanes"`
	MemUse   *float64 `json:"mem_use"`
}

type System struct {
	CPUName   string     `json:"cpu_name"`
	Cores     int        `json:"cores"`
	Threads   int        `json:"threads"`
	Uptime    float64    `json:"uptime"`
	Load      [3]float64 `json:"load"`
	Busy      *float64   `json:"busy"`
	PerThread []float64  `json:"per_thread"`
	CPUTemp   *float64   `json:"cpu_temp"`
	CCDs      []CCD      `json:"ccds"`
	CPUWatts  *float64   `json:"cpu_watts"`
	NVMe      []float64  `json:"nvme"` // drive temperature first, then its extra sensors
	RAMUsed   float64    `json:"ram_used"`
	RAMTotal  float64    `json:"ram_total"` // GiB
	SwapUsed  float64    `json:"swap_used"`
	SwapTotal float64    `json:"swap_total"`
	DiskUsed  float64    `json:"disk_used"`
	DiskTotal float64    `json:"disk_total"`
	DiskFree  float64    `json:"disk_free"`
	Link      string     `json:"link"`
	Rx        float64    `json:"rx"` // MiB/s
	Tx        float64    `json:"tx"`
}

type CCD struct {
	Name string  `json:"name"`
	Temp float64 `json:"temp"`
}

type History struct {
	Time     []float64   `json:"time"`      // unix seconds of the watts and temperatures
	DutyTime []float64   `json:"duty_time"` // unix seconds of the fan decisions
	CPUWatts []float64   `json:"cpu_watts"`
	CPUTemp  []float64   `json:"cpu_temp"`
	Duty     []float64   `json:"duty"`
	GPUWatts [][]float64 `json:"gpu_watts"`
	GPUTemp  [][]float64 `json:"gpu_temp"`
}

const historyLen = 180

func push(s []float64, v *float64) []float64 {
	if v == nil {
		return s
	}
	s = append(s, *v)
	if len(s) > historyLen {
		s = append([]float64(nil), s[len(s)-historyLen:]...)
	}
	return s
}
