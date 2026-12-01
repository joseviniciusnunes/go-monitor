package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConnectBrokerOffline(t *testing.T) {
	// Reserva uma porta livre e a fecha: a tentativa de conexão será recusada.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	l.Close()

	cfg := Config{
		Broker:               "tcp://" + addr,
		Topic:                "/homeassistant/go-monitor/test/metrics",
		MonitorID:            "test",
		DiscoveryPrefix:      "homeassistant",
		DeviceName:           "Test",
		LogLevel:             logLevelError,
		ConnectTimeout:       time.Second,
		ConnectRetryInterval: 100 * time.Millisecond,
	}
	client := newMQTTClient(cfg)
	defer client.Disconnect(0)

	start := time.Now()
	if connect(client, cfg) {
		t.Fatal("connect deveria falhar com o broker indisponível")
	}
	if elapsed := time.Since(start); elapsed > cfg.ConnectTimeout+2*time.Second {
		t.Errorf("tentativa de conexão demorou %s, esperado no máximo ~%s", elapsed, cfg.ConnectTimeout)
	}
}

func TestLoadConfigMQTTRetry(t *testing.T) {
	t.Setenv("MQTT_CONNECT_TIMEOUT", "2")
	t.Setenv("MQTT_RETRY_INTERVAL", "10")

	cfg := loadConfig()
	if cfg.ConnectTimeout != 2*time.Second {
		t.Errorf("ConnectTimeout = %s, want 2s", cfg.ConnectTimeout)
	}
	if cfg.ConnectRetryInterval != 10*time.Second {
		t.Errorf("ConnectRetryInterval = %s, want 10s", cfg.ConnectRetryInterval)
	}
}

func TestLoadConfigMQTTRetryDefaults(t *testing.T) {
	// Valores inválidos (<= 0) devem cair nos padrões de 5s/30s.
	t.Setenv("MQTT_CONNECT_TIMEOUT", "0")
	t.Setenv("MQTT_RETRY_INTERVAL", "-3")

	cfg := loadConfig()
	if cfg.ConnectTimeout != mqttConnectTimeout {
		t.Errorf("ConnectTimeout = %s, want %s", cfg.ConnectTimeout, mqttConnectTimeout)
	}
	if cfg.ConnectRetryInterval != mqttConnectRetryInterval {
		t.Errorf("ConnectRetryInterval = %s, want %s", cfg.ConnectRetryInterval, mqttConnectRetryInterval)
	}
}

// TestRunReconnects verifica de ponta a ponta que o monitor volta a publicar
// depois que o broker cai e volta ao ar.
func TestRunReconnects(t *testing.T) {
	if testing.Short() {
		t.Skip("teste de integração de rede")
	}

	broker := newFakeBroker(t, 0)
	port := broker.port()

	cfg := Config{
		Broker:               fmt.Sprintf("tcp://127.0.0.1:%d", port),
		Topic:                "/homeassistant/go-monitor/test/metrics",
		MonitorID:            "test",
		DiscoveryPrefix:      "homeassistant",
		DeviceName:           "Test",
		LogLevel:             logLevelError,
		SysfsRoot:            "/sys",
		DiskPath:             "/",
		PublishInterval:      200 * time.Millisecond,
		ConnectTimeout:       time.Second,
		ConnectRetryInterval: 300 * time.Millisecond,
	}

	stop := make(chan os.Signal)
	done := make(chan struct{})
	go func() {
		run(cfg, stop)
		close(done)
	}()

	waitFor(t, "conexão inicial e publicações", func() bool {
		connects, publishes := broker.counts()
		return connects == 1 && publishes >= 2
	})

	// Derruba o broker e garante que ao menos uma tentativa de reconexão falha.
	broker.stop()
	time.Sleep(2 * cfg.ConnectRetryInterval)

	// Sobe o broker de novo na mesma porta.
	broker2 := newFakeBroker(t, port)
	defer broker2.stop()

	waitFor(t, "reconexão e novas publicações", func() bool {
		connects, publishes := broker2.counts()
		return connects >= 1 && publishes >= 2
	})

	close(stop)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("run não encerrou após o sinal de parada")
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout esperando: %s", what)
}

// fakeBroker é um broker MQTT mínimo para testes: aceita conexões, responde ao
// CONNECT com CONNACK, responde PINGREQ e conta conexões e publicações.
type fakeBroker struct {
	ln net.Listener

	mu        sync.Mutex
	connects  int
	publishes int
	conns     []net.Conn
}

func newFakeBroker(t *testing.T, port int) *fakeBroker {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("fake broker listen: %v", err)
	}
	b := &fakeBroker{ln: ln}
	go b.accept()
	return b
}

func (b *fakeBroker) port() int {
	return b.ln.Addr().(*net.TCPAddr).Port
}

func (b *fakeBroker) accept() {
	for {
		c, err := b.ln.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		b.conns = append(b.conns, c)
		b.mu.Unlock()
		go b.handle(c)
	}
}

func (b *fakeBroker) handle(c net.Conn) {
	defer c.Close()
	for {
		typ, err := readMQTTPacket(c)
		if err != nil {
			return
		}
		switch typ & 0xf0 {
		case 0x10: // CONNECT
			b.mu.Lock()
			b.connects++
			b.mu.Unlock()
			if _, err := c.Write([]byte{0x20, 0x02, 0x00, 0x00}); err != nil { // CONNACK
				return
			}
		case 0x30: // PUBLISH (QoS 0)
			b.mu.Lock()
			b.publishes++
			b.mu.Unlock()
		case 0xc0: // PINGREQ
			if _, err := c.Write([]byte{0xd0, 0x00}); err != nil { // PINGRESP
				return
			}
		case 0xe0: // DISCONNECT
			return
		}
	}
}

func (b *fakeBroker) counts() (connects, publishes int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.connects, b.publishes
}

func (b *fakeBroker) stop() {
	b.ln.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.conns {
		c.Close()
	}
}

// readMQTTPacket lê um pacote MQTT (cabeçalho fixo + remaining length) e
// devolve o byte do cabeçalho, cujo nibble alto identifica o tipo.
func readMQTTPacket(r io.Reader) (byte, error) {
	var hdr [1]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, err
	}

	length, mult := 0, 1
	for {
		var b [1]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, err
		}
		length += int(b[0]&0x7f) * mult
		if b[0]&0x80 == 0 {
			break
		}
		mult *= 128
		if mult > 128*128*128 {
			return 0, fmt.Errorf("remaining length inválido")
		}
	}
	if length > 0 {
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			return 0, err
		}
	}
	return hdr[0], nil
}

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

func TestLoadConfigExtraDisk(t *testing.T) {
	t.Setenv("EXTRA_DISK_PATH", "/media/usb-backup/")
	t.Setenv("EXTRA_DISK_NAME", "")

	cfg := loadConfig()
	if cfg.ExtraDiskPath != "/media/usb-backup/" {
		t.Errorf("ExtraDiskPath = %q, want %q", cfg.ExtraDiskPath, "/media/usb-backup/")
	}
	// Sem apelido definido, usa o nome do diretório de montagem.
	if cfg.ExtraDiskName != "usb-backup" {
		t.Errorf("ExtraDiskName = %q, want %q", cfg.ExtraDiskName, "usb-backup")
	}
}

func TestIsMounted(t *testing.T) {
	// "/" é sempre um ponto de montagem.
	if !isMounted("/") {
		t.Error(`isMounted("/") = false, want true`)
	}
	// Caminho inexistente nunca está montado.
	if isMounted("/caminho/que/nao/existe") {
		t.Error("caminho inexistente não deveria estar montado")
	}
}

func TestDiscoverySensorsExtraDisk(t *testing.T) {
	base := Config{ExtraDiskName: "usb-backup"}

	semDisco := discoverySensors(base)
	if len(semDisco) != 8 {
		t.Fatalf("sem disco extra: %d sensores, want 8", len(semDisco))
	}

	base.ExtraDiskPath = "/media/usb"
	comDisco := discoverySensors(base)
	if len(comDisco) != len(semDisco)+3 {
		t.Fatalf("com disco extra: %d sensores, want %d", len(comDisco), len(semDisco)+3)
	}

	// Os últimos três sensores devem apontar para extra_disk.*
	wantKeys := []string{"extra_disk.used", "extra_disk.total", "extra_disk.percent"}
	for i, wantKey := range wantKeys {
		if got := comDisco[len(semDisco)+i].key; got != wantKey {
			t.Errorf("chave do sensor %d = %q, want %q", i, got, wantKey)
		}
	}
}

func TestExtraDiskMountedConfig(t *testing.T) {
	cfg := Config{
		ExtraDiskName:   "usb backup",
		DiscoveryPrefix: "homeassistant",
		Topic:           "/homeassistant/go-monitor/pi/metrics",
	}
	device := map[string]any{"identifiers": []string{"go-monitor-pi"}}

	topic, payload := extraDiskMountedConfig(cfg, "go-monitor-pi", device)
	wantTopic := "homeassistant/binary_sensor/go-monitor-pi/usb_backup_Mounted/config"
	if topic != wantTopic {
		t.Errorf("topic = %q, want %q", topic, wantTopic)
	}
	if payload["name"] != "usb backup Mounted" {
		t.Errorf("name = %v", payload["name"])
	}
	tmpl, _ := payload["value_template"].(string)
	if !strings.Contains(tmpl, "extra_disk.mounted") {
		t.Errorf("value_template deveria referenciar extra_disk.mounted, got %q", tmpl)
	}
}

func TestCollectExtraDiskNotMounted(t *testing.T) {
	// Diretório inexistente (disco desconectado) deve reportar tudo zerado.
	d := collectExtraDisk("/caminho/que/nao/existe", "Teste")
	if d == nil {
		t.Fatal("collectExtraDisk retornou nil")
	}
	if d.Mounted {
		t.Error("Mounted = true, want false")
	}
	if d.Used != 0 || d.Total != 0 || d.Percent != 0 {
		t.Errorf("métricas deveriam ser 0, obtido used=%d total=%d percent=%d", d.Used, d.Total, d.Percent)
	}
	if d.UsedFormatted != "0 B" || d.TotalFormatted != "0 B" {
		t.Errorf("valores formatados deveriam ser \"0 B\", obtido %q e %q", d.UsedFormatted, d.TotalFormatted)
	}
	if d.Name != "Teste" || d.Path != "/caminho/que/nao/existe" {
		t.Errorf("identificação inesperada: name=%q path=%q", d.Name, d.Path)
	}
}

func TestCollectExtraDiskDirNotMounted(t *testing.T) {
	// Diretório real, mas que não é ponto de montagem: é exatamente o cenário
	// de um disco desconectado. Não pode reportar o uso do sistema raiz.
	dir := t.TempDir()
	if isMounted(dir) {
		t.Skip("diretório temporário é um ponto de montagem neste ambiente")
	}

	d := collectExtraDisk(dir, "Temp")
	if d.Mounted {
		t.Error("Mounted = true, want false")
	}
	if d.Used != 0 || d.Total != 0 || d.Percent != 0 {
		t.Errorf("métricas deveriam ser 0, obtido used=%d total=%d percent=%d", d.Used, d.Total, d.Percent)
	}
}

func TestCollectExtraDiskMounted(t *testing.T) {
	// /dev/shm é um tmpfs montado na maioria dos Linux; se não existir,
	// o teste é ignorado.
	if !isMounted("/dev/shm") {
		t.Skip("/dev/shm não está montado neste ambiente")
	}

	d := collectExtraDisk("/dev/shm", "Shm")
	if !d.Mounted {
		t.Fatal("Mounted = false, want true")
	}
	if d.Total == 0 {
		t.Error("Total deveria ser maior que 0 para um disco montado")
	}
}
