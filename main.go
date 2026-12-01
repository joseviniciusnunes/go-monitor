package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
)

// Níveis de log suportados.
const (
	logLevelError   = "error"
	logLevelVerbose = "verbose"
)

// Config guarda as configurações carregadas de variáveis de ambiente.
type Config struct {
	Broker          string
	User            string
	Password        string
	Topic           string
	PublishInterval time.Duration
	// LogLevel controla a verbosidade: "error" (apenas erros) ou "verbose" (tudo).
	LogLevel string
	// SysfsRoot é o caminho raiz do sysfs do host (ex.: /host/sys).
	SysfsRoot string
	// DiskPath é o caminho da partição a monitorar (ex.: /host/root).
	DiskPath string
	// ExtraDiskPath é o caminho onde um disco adicional (ex.: USB externo) está
	// montado, já visível de dentro do container. Vazio desabilita o sensor.
	ExtraDiskPath string
	// ExtraDiskName é o apelido do disco adicional exibido no Home Assistant.
	// Se vazio, usa o nome do diretório de montagem.
	ExtraDiskName string
	// DiscoveryPrefix é o prefixo do MQTT discovery do Home Assistant (ex.: homeassistant).
	DiscoveryPrefix string
	// DeviceName é o nome do dispositivo exibido no Home Assistant.
	DeviceName string
	// MonitorID é o identificador ÚNICO da instância. Usado para gerar o tópico
	// MQTT padrão, o ID do dispositivo no HA e o client ID do broker.
	// Deve ser diferente para cada monitor rodando na mesma rede.
	MonitorID string
	// ConnectTimeout é o tempo máximo de cada tentativa de conexão MQTT.
	ConnectTimeout time.Duration
	// ConnectRetryInterval é o intervalo entre tentativas enquanto o broker
	// estiver indisponível.
	ConnectRetryInterval time.Duration
}

// loadConfig lê as configurações de variáveis de ambiente.
func loadConfig() Config {
	// Identificador único da instância. Se não definido, deriva do DEVICE_NAME.
	monitorID := sanitizeID(getEnv("MONITOR_ID", getEnv("DEVICE_NAME", "default")))
	if monitorID == "" {
		monitorID = "default"
	}

	// Disco adicional opcional (ex.: HD/SSD USB). O caminho deve ser o ponto de
	// montagem visível de dentro do container.
	extraDiskPath := getEnv("EXTRA_DISK_PATH", "")
	extraDiskName := getEnv("EXTRA_DISK_NAME", "")
	if extraDiskPath != "" && extraDiskName == "" {
		extraDiskName = filepath.Base(filepath.Clean(extraDiskPath))
		if extraDiskName == "/" || extraDiskName == "." {
			extraDiskName = "Extra Disk"
		}
	}

	// Política de conexão MQTT (em segundos).
	connectTimeout := time.Duration(getEnvInt("MQTT_CONNECT_TIMEOUT", int(mqttConnectTimeout/time.Second))) * time.Second
	if connectTimeout <= 0 {
		connectTimeout = mqttConnectTimeout
	}
	connectRetryInterval := time.Duration(getEnvInt("MQTT_RETRY_INTERVAL", int(mqttConnectRetryInterval/time.Second))) * time.Second
	if connectRetryInterval <= 0 {
		connectRetryInterval = mqttConnectRetryInterval
	}

	return Config{
		Broker:          getEnv("MQTT_BROKER", "tcp://192.168.1.100:1883"),
		User:            getEnv("MQTT_USER", ""),
		Password:        getEnv("MQTT_PASSWORD", ""),
		Topic:           "/homeassistant/go-monitor/" + monitorID + "/metrics",
		PublishInterval: time.Duration(getEnvInt("PUBLISH_INTERVAL", 60)) * time.Second,
		LogLevel:        getEnv("LOG_LEVEL", logLevelError),
		SysfsRoot:       getEnv("SYSFS_ROOT", "/sys"),
		DiskPath:        getEnv("DISK_PATH", "/"),
		ExtraDiskPath:   extraDiskPath,
		ExtraDiskName:   extraDiskName,
		DiscoveryPrefix: getEnv("DISCOVERY_PREFIX", "homeassistant"),
		DeviceName:      getEnv("DEVICE_NAME", "Go Monitor"),
		MonitorID:       monitorID,

		ConnectTimeout:       connectTimeout,
		ConnectRetryInterval: connectRetryInterval,
	}
}

// verbose indica se o nível de log atual é "verbose".
func (cfg Config) verbose() bool {
	return cfg.LogLevel == logLevelVerbose
}

// logInfo registra mensagens informativas somente no modo verbose.
func (cfg Config) logInfo(format string, v ...any) {
	if cfg.verbose() {
		log.Printf(format, v...)
	}
}

// logError registra erros sempre, independentemente do nível de log.
func (cfg Config) logError(format string, v ...any) {
	log.Printf("ERRO: "+format, v...)
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getEnvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// ExtraDiskMetrics agrupa as métricas de um disco adicional (ex.: USB externo).
// Quando o caminho não está montado, todos os valores ficam zerados e
// Mounted=false, para não reportar o uso do sistema de arquivos raiz.
type ExtraDiskMetrics struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	Mounted        bool   `json:"mounted"`
	Used           uint64 `json:"used"`
	Total          uint64 `json:"total"`
	Percent        int    `json:"percent"`
	UsedFormatted  string `json:"used_formatted"`
	TotalFormatted string `json:"total_formatted"`
}

// Metrics agrupa as métricas publicadas via MQTT.
type Metrics struct {
	CPUPercent         float64 `json:"cpu_percent"`
	CPUTemperature     float64 `json:"cpu_temperature"`
	RAMUsed            uint64  `json:"ram_used"`
	RAMTotal           uint64  `json:"ram_total"`
	RAMPercent         int     `json:"ram_percent"`
	RAMUsedFormatted   string  `json:"ram_used_formatted"`
	RAMTotalFormatted  string  `json:"ram_total_formatted"`
	DiskUsed           uint64  `json:"disk_used"`
	DiskTotal          uint64  `json:"disk_total"`
	DiskPercent        int     `json:"disk_percent"`
	DiskUsedFormatted  string  `json:"disk_used_formatted"`
	DiskTotalFormatted string  `json:"disk_total_formatted"`
	// ExtraDisk só é publicado quando EXTRA_DISK_PATH está configurado.
	ExtraDisk *ExtraDiskMetrics `json:"extra_disk,omitempty"`
	Hostname  string            `json:"hostname"`
	Timestamp int64             `json:"timestamp"`
}

// Valores padrão da política de conexão MQTT (podem ser alterados por
// MQTT_CONNECT_TIMEOUT e MQTT_RETRY_INTERVAL, em segundos).
const (
	// mqttConnectTimeout é o tempo máximo de cada tentativa de conexão.
	mqttConnectTimeout = 5 * time.Second
	// mqttConnectRetryInterval é o intervalo entre tentativas enquanto o
	// broker estiver indisponível.
	mqttConnectRetryInterval = 30 * time.Second
)

func main() {
	cfg := loadConfig()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	run(cfg, stop)
}

// run conecta, publica no intervalo configurado e tenta reconectar a cada
// cfg.ConnectRetryInterval até receber um sinal em stop.
func run(cfg Config, stop <-chan os.Signal) {
	client := newMQTTClient(cfg)
	defer client.Disconnect(250)

	// Tentativa inicial. Se o broker estiver fora do ar o processo NÃO encerra:
	// as próximas tentativas acontecem a cada cfg.ConnectRetryInterval.
	connect(client, cfg)

	ticker := time.NewTicker(cfg.PublishInterval)
	defer ticker.Stop()

	// Ticker dedicado à reconexão, independente do intervalo de publicação.
	retryTicker := time.NewTicker(cfg.ConnectRetryInterval)
	defer retryTicker.Stop()

	for {
		select {
		case <-ticker.C:
			// Sem conexão, a publicação é pulada; a reconexão é feita pelo
			// retryTicker para manter a cadência configurada.
			if !client.IsConnectionOpen() {
				continue
			}
			publish(client, cfg)
		case <-retryTicker.C:
			if client.IsConnectionOpen() {
				continue
			}
			cfg.logInfo("Broker MQTT indisponível, tentando reconectar...")
			connect(client, cfg)
		case <-stop:
			cfg.logInfo("Encerrando...")
			return
		}
	}
}

// newMQTTClient configura e retorna um cliente MQTT. A reconexão é controlada
// pelo run (uma tentativa a cada cfg.ConnectRetryInterval, com timeout de
// cfg.ConnectTimeout), por isso o auto-reconnect do paho é desativado: ele só
// age depois de uma primeira conexão bem-sucedida e usa backoff exponencial
// (até 10 minutos entre tentativas por padrão).
func newMQTTClient(cfg Config) mqtt.Client {
	opts := mqtt.NewClientOptions().
		AddBroker(cfg.Broker).
		SetClientID("go-monitor-" + cfg.MonitorID).
		SetUsername(cfg.User).
		SetPassword(cfg.Password).
		SetAutoReconnect(false).
		SetConnectRetry(false).
		SetConnectTimeout(cfg.ConnectTimeout)

	return mqtt.NewClient(opts)
}

// connect faz uma única tentativa de conexão, limitada a cfg.ConnectTimeout.
// Em caso de sucesso republica o discovery e envia as métricas imediatamente,
// para o Home Assistant não ficar sem dados até o próximo intervalo.
func connect(client mqtt.Client, cfg Config) bool {
	token := client.Connect()
	if !token.WaitTimeout(cfg.ConnectTimeout) {
		cfg.logError("Timeout (%s) ao conectar ao broker MQTT", cfg.ConnectTimeout)
		return false
	}
	if err := token.Error(); err != nil {
		cfg.logError("Erro ao conectar ao broker MQTT: %v", err)
		return false
	}

	cfg.logInfo("Conectado ao broker MQTT")
	publishDiscovery(client, cfg)
	publish(client, cfg)
	return true
}

// publish coleta as métricas e as publica no tópico MQTT.
func publish(client mqtt.Client, cfg Config) {
	m := collectMetrics(cfg)

	payload, err := json.Marshal(m)
	if err != nil {
		cfg.logError("Erro ao serializar métricas: %v", err)
		return
	}

	token := client.Publish(cfg.Topic, 0, false, payload)
	token.Wait()
	if token.Error() != nil {
		cfg.logError("Erro ao publicar métricas: %v", token.Error())
		return
	}
	cfg.logInfo("Métricas publicadas em %s", cfg.Topic)
}

// sensorDef descreve um sensor numérico publicado no discovery do Home
// Assistant. key é o caminho da chave no JSON (ex.: "ram_used" ou
// "extra_disk.used") e formatted é o template exibido nos atributos.
type sensorDef struct {
	name      string
	key       string
	unit      string
	icon      string
	formatted string
}

// discoverySensors monta a lista de sensores publicados no discovery,
// incluindo os do disco adicional quando ele estiver configurado.
func discoverySensors(cfg Config) []sensorDef {
	sensors := []sensorDef{
		{"CPU Temperature", "cpu_temperature", "°C", "mdi:thermometer", "{{ value_json.cpu_temperature }}°C"},
		{"CPU Usage", "cpu_percent", "%", "mdi:cpu-64-bit", "{{ value_json.cpu_percent }}%"},
		{"RAM Used", "ram_used", "B", "mdi:memory", "{{ value_json.ram_used_formatted }}"},
		{"RAM Total", "ram_total", "B", "mdi:memory", "{{ value_json.ram_total_formatted }}"},
		{"RAM Percent", "ram_percent", "%", "mdi:memory", "{{ value_json.ram_percent }}%"},
		{"Disk Used", "disk_used", "B", "mdi:harddisk", "{{ value_json.disk_used_formatted }}"},
		{"Disk Total", "disk_total", "B", "mdi:harddisk", "{{ value_json.disk_total_formatted }}"},
		{"Disk Percent", "disk_percent", "%", "mdi:harddisk", "{{ value_json.disk_percent }}%"},
	}

	// Sensores do disco adicional (ex.: USB externo), quando configurado.
	if cfg.ExtraDiskPath != "" {
		name := cfg.ExtraDiskName
		sensors = append(sensors,
			sensorDef{name + " Used", "extra_disk.used", "B", "mdi:usb-flash-drive", "{{ value_json.extra_disk.used_formatted }}"},
			sensorDef{name + " Total", "extra_disk.total", "B", "mdi:usb-flash-drive", "{{ value_json.extra_disk.total_formatted }}"},
			sensorDef{name + " Percent", "extra_disk.percent", "%", "mdi:usb-flash-drive", "{{ value_json.extra_disk.percent }}%"},
		)
	}

	return sensors
}

// publishDiscovery publica os configs de discovery do Home Assistant
// para cada sensor, permitindo que o HA os descubra automaticamente.
func publishDiscovery(client mqtt.Client, cfg Config) {
	// Identificador ÚNICO do dispositivo por instância, derivado do
	// MONITOR_ID (variável de ambiente que deve ser única por monitor).
	deviceID := "go-monitor-" + cfg.MonitorID

	device := map[string]any{
		"identifiers":  []string{deviceID},
		"name":         cfg.DeviceName,
		"manufacturer": "go-monitor",
		"model":        cfg.DeviceName,
	}

	for _, s := range discoverySensors(cfg) {
		// Tópico de discovery: <prefix>/sensor/<device_id>/<object_id>/config
		objectID := sanitizeID(s.name)
		topic := fmt.Sprintf("%s/sensor/%s/%s/config", cfg.DiscoveryPrefix, deviceID, objectID)

		payload := map[string]any{
			"name":                s.name,
			"unique_id":           deviceID + "_" + objectID,
			"state_topic":         cfg.Topic,
			"value_template":      "{{ value_json." + s.key + " }}",
			"unit_of_measurement": s.unit,
			"icon":                s.icon,
			// Necessário para que o HA registre estatísticas de longo prazo.
			"state_class": "measurement",
			// Atributos: valor formatado e data da última leitura.
			"json_attributes_topic":    cfg.Topic,
			"json_attributes_template": fmt.Sprintf("{\"formatted\": \"%s\", \"last_reading\": \"{{ value_json.timestamp | timestamp_local }}\"}", s.formatted),
			"device":                   device,
		}

		data, err := json.Marshal(payload)
		if err != nil {
			cfg.logError("Erro ao serializar discovery de %s: %v", s.name, err)
			continue
		}

		token := client.Publish(topic, 0, true, data)
		token.Wait()
		if token.Error() != nil {
			cfg.logError("Erro ao publicar discovery de %s: %v", s.name, token.Error())
			continue
		}
		cfg.logInfo("Discovery publicado para %s em %s", s.name, topic)
	}

	if cfg.ExtraDiskPath != "" {
		publishExtraDiskMounted(client, cfg, deviceID, device)
	}
}

// extraDiskMountedConfig monta o tópico e o payload do binary_sensor que
// informa se o disco adicional está montado (ON) ou não (OFF).
func extraDiskMountedConfig(cfg Config, deviceID string, device map[string]any) (string, map[string]any) {
	name := cfg.ExtraDiskName + " Mounted"
	objectID := sanitizeID(name)
	// Tópico de discovery: <prefix>/binary_sensor/<device_id>/<object_id>/config
	topic := fmt.Sprintf("%s/binary_sensor/%s/%s/config", cfg.DiscoveryPrefix, deviceID, objectID)

	payload := map[string]any{
		"name":           name,
		"unique_id":      deviceID + "_" + objectID,
		"state_topic":    cfg.Topic,
		"value_template": "{{ 'ON' if value_json.extra_disk.mounted else 'OFF' }}",
		"icon":           "mdi:usb-flash-drive",
		"device":         device,
	}
	return topic, payload
}

// publishExtraDiskMounted publica o binary_sensor de status de montagem.
func publishExtraDiskMounted(client mqtt.Client, cfg Config, deviceID string, device map[string]any) {
	topic, payload := extraDiskMountedConfig(cfg, deviceID, device)
	name := cfg.ExtraDiskName + " Mounted"

	data, err := json.Marshal(payload)
	if err != nil {
		cfg.logError("Erro ao serializar discovery de %s: %v", name, err)
		return
	}

	token := client.Publish(topic, 0, true, data)
	token.Wait()
	if token.Error() != nil {
		cfg.logError("Erro ao publicar discovery de %s: %v", name, token.Error())
		return
	}
	cfg.logInfo("Discovery publicado para %s em %s", name, topic)
}

// sanitizeID remove caracteres inválidos para IDs do Home Assistant.
func sanitizeID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// collectMetrics coleta uso e temperatura da CPU, uso de RAM e uso de disco.
func collectMetrics(cfg Config) Metrics {
	m := Metrics{Timestamp: time.Now().Unix()}

	if hn, err := os.Hostname(); err == nil {
		m.Hostname = hn
	}

	m.CPUPercent = readCPUPercent()
	m.CPUTemperature = readCPUTemperature(cfg.SysfsRoot)
	if cfg.verbose() {
		logThermalZones(cfg.SysfsRoot + "/class/thermal")
	}

	if vm, err := mem.VirtualMemory(); err == nil {
		m.RAMUsed = vm.Used
		m.RAMTotal = vm.Total
		m.RAMPercent = int(vm.UsedPercent)
		m.RAMUsedFormatted = formatBytes(vm.Used)
		m.RAMTotalFormatted = formatBytes(vm.Total)
	}

	if du, err := disk.Usage(cfg.DiskPath); err == nil {
		m.DiskUsed = du.Used
		m.DiskTotal = du.Total
		m.DiskPercent = int(du.UsedPercent)
		m.DiskUsedFormatted = formatBytes(du.Used)
		m.DiskTotalFormatted = formatBytes(du.Total)
	}

	if cfg.ExtraDiskPath != "" {
		m.ExtraDisk = collectExtraDisk(cfg.ExtraDiskPath, cfg.ExtraDiskName)
	}

	return m
}

// collectExtraDisk coleta o uso de um disco adicional (ex.: USB externo). Se o
// caminho não for um ponto de montagem ativo — disco desconectado, por exemplo
// — devolve as métricas zeradas com mounted=false, evitando reportar o uso do
// sistema de arquivos raiz onde o diretório de montagem fica.
func collectExtraDisk(path, name string) *ExtraDiskMetrics {
	d := &ExtraDiskMetrics{
		Name:           name,
		Path:           path,
		UsedFormatted:  formatBytes(0),
		TotalFormatted: formatBytes(0),
	}

	if !isMounted(path) {
		return d
	}

	du, err := disk.Usage(path)
	if err != nil {
		return d
	}

	d.Mounted = true
	d.Used = du.Used
	d.Total = du.Total
	d.Percent = int(du.UsedPercent)
	d.UsedFormatted = formatBytes(du.Used)
	d.TotalFormatted = formatBytes(du.Total)
	return d
}

// isMounted informa se o caminho é um ponto de montagem ativo. Sem essa
// verificação, um disco externo desconectado seria reportado com o uso do
// sistema de arquivos raiz, pois o diretório de montagem continua existindo.
func isMounted(path string) bool {
	target := filepath.Clean(path)

	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return false
	}

	// 1) Se o device do caminho difere do device do diretório pai, então o
	// caminho é um ponto de montagem. Funciona também para bind mounts.
	if dev, err := deviceID(target); err == nil {
		if parent := filepath.Dir(target); parent != target {
			if parentDev, err := deviceID(parent); err == nil && parentDev != dev {
				return true
			}
		}
	}

	// 2) Bind mounts de um subdiretório podem manter o mesmo device do pai;
	// nesse caso confere a lista de montagens ativas. all=true inclui bind
	// mounts e sistemas de arquivos como vfat/exfat.
	parts, err := disk.Partitions(true)
	if err != nil {
		return false
	}
	for _, p := range parts {
		if filepath.Clean(p.Mountpoint) == target {
			return true
		}
	}
	return false
}

// deviceID retorna o identificador do device (st_dev) do caminho.
func deviceID(path string) (uint64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("stat sem informações de device")
	}
	return uint64(st.Dev), nil
}

// formatBytes converte bytes em uma representação legível (KB/MB/GB).
func formatBytes(b uint64) string {
	const gb = 1024 * 1024 * 1024
	const mb = 1024 * 1024
	const kb = 1024
	switch {
	case b >= gb:
		return fmt.Sprintf("%.2f GB", float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%.2f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.2f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// cpuSampleInterval é a janela de amostragem do uso da CPU. Com uma janela
// maior que zero o gopsutil compara duas leituras de /proc/stat, retornando o
// percentual do próprio intervalo — e não a média desde o boot, que seria o
// resultado da primeira chamada no modo "desde a última chamada".
const cpuSampleInterval = 200 * time.Millisecond

// readCPUPercent mede o uso total da CPU (0-100) em uma janela curta de
// amostragem. Retorna 0 se a leitura não estiver disponível.
func readCPUPercent() float64 {
	percents, err := cpu.Percent(cpuSampleInterval, false)
	if err != nil || len(percents) == 0 {
		return 0
	}
	// Arredonda para uma casa decimal (ex.: 12.34 -> 12.3).
	return math.Round(percents[0]*10) / 10
}

// readCPUTemperature lê a temperatura da CPU diretamente do sysfs do host.
// Retorna 0 se o sensor não estiver disponível.
func readCPUTemperature(sysfsRoot string) float64 {
	// 1) Sensores de CPU em hwmon: k10temp (AMD) e coretemp (Intel).
	if t := findSensorTemp(sysfsRoot+"/class/hwmon", "k10temp"); t > 0 {
		return t
	}
	if t := findSensorTemp(sysfsRoot+"/class/hwmon", "coretemp"); t > 0 {
		return t
	}

	// 2) Zonas térmicas de CPU/SOC (Intel x86_pkg_temp, Rockchip RK3588, etc.).
	thermalDir := sysfsRoot + "/class/thermal"
	for _, zoneType := range []string{
		"x86_pkg_temp",       // Intel
		"soc_thermal",        // Rockchip RK3588 (Orange Pi 4 Pro)
		"cpu_thermal",        // Rockchip RK3588
		"cpub_thermal_zone",  // Rockchip RK3588 (Orange Pi 4 Pro) - CPU big cores
		"cpul_thermal_zone",  // Rockchip RK3588 (Orange Pi 4 Pro) - CPU little cores
		"bigcore0_thermal",   // Rockchip RK3588
		"bigcore1_thermal",   // Rockchip RK3588
		"littlecore_thermal", // Rockchip RK3588
		"center_thermal",     // Rockchip RK3588
		"gpu_thermal",        // Rockchip RK3588
		"gpu_thermal_zone",   // Orange Pi 4 Pro
		"npu_thermal",        // Rockchip RK3588
		"npu_thermal_zone",   // Orange Pi 4 Pro
		"cpu-thermal",        // Allwinner H3 (Orange Pi PC Plus) - kernel mainline
		"soc-thermal",        // Allwinner H3
		"cpu",                // Allwinner H3 (H3 BSP/kernel 4.x)
		"soc",                // Allwinner H3
	} {
		if t := findThermalZoneTemp(thermalDir, zoneType); t > 0 {
			return t
		}
	}

	// 3) Fallback genérico: primeira zona térmica com temperatura válida.
	if t := firstThermalZoneTemp(thermalDir); t > 0 {
		return t
	}
	return 0
}

// logThermalZones lista as zonas térmicas disponíveis (para diagnóstico).
func logThermalZones(thermalDir string) {
	entries, err := os.ReadDir(thermalDir)
	if err != nil {
		log.Printf("ERRO: não foi possível ler %s: %v", thermalDir, err)
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "thermal_zone") {
			continue
		}
		zone := thermalDir + "/" + e.Name()

		// O sysfs segue symlinks; para o alvo para verificar se é diretório.
		info, err := os.Stat(zone)
		if err != nil || !info.IsDir() {
			continue
		}
		typeData, err := os.ReadFile(zone + "/type")
		if err != nil {
			continue
		}
		temp := readTempMillidegrees(zone + "/temp")
		log.Printf("Zona térmica %s: tipo=%s temp=%.1f°C", e.Name(), strings.TrimSpace(string(typeData)), temp)
	}
}

// findSensorTemp procura em todos os hwmons um sensor com o nome dado
// (ex.: k10temp, coretemp) e retorna sua temperatura em graus Celsius.
func findSensorTemp(hwmonDir, sensorName string) float64 {
	entries, err := os.ReadDir(hwmonDir)
	if err != nil {
		return 0
	}

	for _, e := range entries {
		hwmon := hwmonDir + "/" + e.Name()

		// O sysfs usa symlinks; verifica o alvo, não o link.
		info, err := os.Stat(hwmon)
		if err != nil || !info.IsDir() {
			continue
		}

		nameData, err := os.ReadFile(hwmon + "/name")
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(nameData)) != sensorName {
			continue
		}

		// Dentro do sensor correto, lê o primeiro tempN_input.
		inputs, err := os.ReadDir(hwmon)
		if err != nil {
			continue
		}
		for _, in := range inputs {
			name := in.Name()
			if !strings.HasPrefix(name, "temp") || !strings.HasSuffix(name, "_input") {
				continue
			}
			return readTempMillidegrees(hwmon + "/" + name)
		}
	}
	return 0
}

// findThermalZoneTemp procura uma zona térmica com o tipo dado
// (ex.: x86_pkg_temp, soc_thermal) e retorna sua temperatura em °C.
func findThermalZoneTemp(thermalDir, zoneType string) float64 {
	entries, err := os.ReadDir(thermalDir)
	if err != nil {
		return 0
	}

	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "thermal_zone") {
			continue
		}
		zone := thermalDir + "/" + e.Name()

		// Segue symlinks (no sysfs, thermal_zoneN são links para diretórios).
		info, err := os.Stat(zone)
		if err != nil || !info.IsDir() {
			continue
		}

		typeData, err := os.ReadFile(zone + "/type")
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(typeData)) != zoneType {
			continue
		}
		return readTempMillidegrees(zone + "/temp")
	}
	return 0
}

// firstThermalZoneTemp retorna a temperatura da primeira zona térmica
// que reportar um valor válido (fallback genérico).
func firstThermalZoneTemp(thermalDir string) float64 {
	entries, err := os.ReadDir(thermalDir)
	if err != nil {
		return 0
	}

	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "thermal_zone") {
			continue
		}
		zone := thermalDir + "/" + e.Name()

		// O sysfs usa symlinks; segue o alvo, não o link.
		info, err := os.Stat(zone)
		if err != nil || !info.IsDir() {
			continue
		}
		if t := readTempMillidegrees(zone + "/temp"); t > 0 {
			return t
		}
	}
	return 0
}

// readTempMillidegrees lê um valor de temperatura em miligraus
// (ex.: 45000 = 45°C) e retorna em graus Celsius.
func readTempMillidegrees(path string) float64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	raw := strings.TrimSpace(string(data))
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0
	}
	// Alguns sensores reportam em miligraus (ex.: 45000 = 45°C).
	if val > 1000 {
		val /= 1000
	}
	return val
}
