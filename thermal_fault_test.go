package main

import (
	"errors"
	"os"
	"testing"
)

func TestHwmonTemperatureFault(t *testing.T) {
	for _, tt := range []struct {
		name  string
		fault string
		err   error
		valid bool
	}{
		{name: "healthy", fault: "0", valid: true},
		{name: "unsupported", err: os.ErrNotExist, valid: true},
		{name: "faulted", fault: "1"},
		{name: "unreadable", err: os.ErrPermission},
		{name: "malformed", fault: "junk"},
		{name: "empty"},
		{name: "invalid boolean", fault: "2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fr := mkMock(map[string]string{
				"hwmon0/temp1_input": "50000",
				"hwmon0/temp1_fault": tt.fault,
				"hwmon0/temp2_input": "40000",
			})
			fr.errs["hwmon0/temp1_fault"] = tt.err
			temps := []HwmonTemp{
				{Input: "hwmon0/temp1_input", LabelName: "Core 0"},
				{Input: "hwmon0/temp2_input", LabelName: "Core 1"},
			}
			prepareThermalOrder(temps, &CoreTopology{})
			var buf []CoreStatus
			cores, err := readThermalFromHwmon(fr, temps, nil, nil, &buf)
			if err != nil {
				t.Fatal(err)
			}
			wantCount := 1
			if tt.valid {
				wantCount = 2
			}
			if len(cores) != wantCount || cores[len(cores)-1].TempC != 40 {
				t.Fatalf("temperatures = %+v; want %d channels ending with 40 C", cores, wantCount)
			}
			if tt.valid && cores[0].TempC != 50 {
				t.Fatalf("healthy temperature = %v; want 50 C", cores[0].TempC)
			}
		})
	}
}

func TestHwmonTemperatureFaultChangesBetweenSamples(t *testing.T) {
	fr := mkMock(map[string]string{
		"hwmon0/temp1_input": "50000",
		"hwmon0/temp1_fault": "0",
	})
	temps := []HwmonTemp{{Input: "hwmon0/temp1_input", LabelName: "Core 0"}}
	prepareThermalOrder(temps, &CoreTopology{})
	if temps[0].faultPath != "hwmon0/temp1_fault" {
		t.Fatalf("cached fault path = %q", temps[0].faultPath)
	}
	var buf []CoreStatus
	for _, fault := range []string{"0", "1", "0"} {
		fr.files["hwmon0/temp1_fault"] = fault
		cores, err := readThermalFromHwmon(fr, temps, nil, nil, &buf)
		if fault == "1" {
			if !errors.Is(err, ErrNoThermalData) || len(cores) != 0 || len(buf) != 0 {
				t.Fatalf("faulted sample = %+v, %v; buffer = %+v", cores, err, buf)
			}
		} else if err != nil || len(cores) != 1 || cores[0].TempC != 50 {
			t.Fatalf("healthy sample = %+v, %v; want 50 C", cores, err)
		}
	}
}
