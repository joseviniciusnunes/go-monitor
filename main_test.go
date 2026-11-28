package main

import "testing"

func TestReadCPUPercent(t *testing.T) {
	// A leitura usa uma janela de amostragem real de /proc/stat.
	for i := 0; i < 2; i++ {
		pct := readCPUPercent()
		if pct < 0 || pct > 100 {
			t.Errorf("Uso de CPU fora do esperado (%v%%), deve estar entre 0-100", pct)
		}
	}
}

func TestReadCPUTemperature(t *testing.T) {
	temp := readCPUTemperature("/sys")
	if temp < 20 || temp > 100 {
		t.Errorf("Temperatura fora do esperado (%v°C). Sensor de CPU real deve estar entre 20-100°C", temp)
	}
}

func TestSanitizeID(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"CPU Temperature", "CPU_Temperature"},
		{"ram_used", "ram_used"},
		{"Disk Percent", "Disk_Percent"},
		{"a b/c:d", "a_b_c_d"},
	}
	for _, c := range cases {
		if got := sanitizeID(c.in); got != c.want {
			t.Errorf("sanitizeID(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
