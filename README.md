# Go Monitor

Monitor de sistema leve escrito em Go que publica métricas de **uso e temperatura da CPU**, **uso de memória RAM** e **uso de disco** via **MQTT** a cada intervalo configurável.

Projetado para rodar em um container Docker e coletar métricas do **host** (não do container), ideal para dispositivos como o **Orange Pi 4 Pro** (Rockchip RK3588) e o **Orange Pi PC Plus** (Allwinner H3).

## 📦 Funcionalidades

- 🔥 **Uso da CPU** — percentual medido entre duas leituras consecutivas de `/proc/stat` (0–100%)
- 🌡️ **Temperatura da CPU** — lida diretamente do sysfs do host (`k10temp`/`coretemp`/`x86_pkg_temp`)
- 🧠 **Uso de memória RAM** — usado, total, percentual e valores formatados (MB/GB)
- 💾 **Uso de disco** — usado, total, percentual e valores formatados (MB/GB)
- 🔌 **Disco adicional opcional (USB externo)** — caminho e apelido configuráveis; reporta `0` quando o disco não está montado
- 📡 **Publicação MQTT** — QoS 0, com reconexão a cada 30s (timeout de 5s por tentativa)
- 🐳 **Container Docker** — imagem mínima (`scratch`), binário estático
- 🏠 **Integração Home Assistant** — tópico compatível com o padrão de autodiscovery

## 📋 Pré-requisitos

- Docker e Docker Compose (para rodar em container)
- Go 1.24+ (para desenvolvimento local)
- Um broker MQTT (ex.: Mosquitto, Home Assistant)

## 🚀 Como usar

### Com Docker Compose

1. Clone o repositório:

   ```bash
   git clone <seu-repo-url>
   cd go-monitor
   ```

2. Ajuste as variáveis de ambiente no `docker-compose.yml` (broker, credenciais, tópico).

3. Suba o container:

   ```bash
   docker compose up -d --build
   ```

### Localmente (sem Docker)

```bash
go run .
```

## ⚙️ Configuração

Toda a configuração é feita por **variáveis de ambiente**:

| Variável | Padrão | Descrição |
| --- | --- | --- |
| `MQTT_BROKER` | `tcp://192.168.1.100:1883` | Endereço do broker MQTT |
| `MQTT_USER` | Usuário do broker |
| `MQTT_PASSWORD` | Senha do broker |
| `MQTT_CONNECT_TIMEOUT` | `5` | Timeout máximo de cada tentativa de conexão (segundos) |
| `MQTT_RETRY_INTERVAL` | `30` | Intervalo entre tentativas quando o broker está indisponível (segundos) |
| `MQTT_TOPIC` | `/homeassistant/go-monitor/metrisc` | Tópico de publicação |
| `PUBLISH_INTERVAL` | `60` | Intervalo de publicação (segundos) |
| `LOG_LEVEL` | `error` | Nível de log: `error` ou `verbose` |
| `SYSFS_ROOT` | `/sys` | Raiz do sysfs do host (para temperatura) |
| `DISK_PATH` | `/` | Partição a monitorar |
| `EXTRA_DISK_PATH` | — (desativado) | Caminho onde um disco adicional (ex.: USB externo) está montado, visível dentro do container |
| `EXTRA_DISK_NAME` | nome do diretório | Apelido do disco adicional exibido no Home Assistant |

### Níveis de log

- **`error`** (padrão) — exibe apenas erros
- **`verbose`** — exibe erros + informações (conexão, publicações, encerramento)

### 🔁 Reconexão MQTT

A conexão com o broker é gerenciada pelo próprio monitor (o auto-reconnect do
paho é desativado, pois ele só funciona após a primeira conexão e usa backoff
exponencial de até 10 minutos):

- **Timeout de 5s** por tentativa (`MQTT_CONNECT_TIMEOUT`);
- **Retry a cada 30s** enquanto o broker estiver fora do ar (`MQTT_RETRY_INTERVAL`);
- Se o broker estiver indisponível **na subida**, o processo **não encerra** —
  continua tentando a cada 30s;
- A cada nova conexão, o discovery do Home Assistant e as métricas são
  republicados imediatamente (sem esperar o próximo `PUBLISH_INTERVAL`);
- Sem conexão, as publicações são puladas para não gerar erros em cascata.

Em modo `verbose` cada tentativa de reconexão é registrada no log.

## 📊 Formato das métricas

As métricas são publicadas como **JSON** no tópico MQTT:

```json
{
  "cpu_percent": 12.3,
  "cpu_temperature": 50.0,
  "ram_used": 7508373504,
  "ram_total": 33489620992,
  "ram_percent": 22,
  "ram_used_formatted": "7.00 GB",
  "ram_total_formatted": "31.19 GB",
  "disk_used": 372022906880,
  "disk_total": 490578284544,
  "disk_percent": 79,
  "disk_used_formatted": "346.47 GB",
  "disk_total_formatted": "456.90 GB",
  "extra_disk": {
    "name": "usb-backup",
    "path": "/host/root/media/usb",
    "mounted": true,
    "used": 128849018880,
    "total": 250059350016,
    "percent": 51,
    "used_formatted": "120.00 GB",
    "total_formatted": "232.89 GB"
  },
  "hostname": "vinicius",
  "timestamp": 1787660212
}
```

> O bloco `extra_disk` só aparece quando `EXTRA_DISK_PATH` está definido.

| Campo | Tipo | Descrição |
| --- | --- | --- |
| `cpu_percent` | float | Uso total da CPU em % (0–100, uma casa decimal) |
| `cpu_temperature` | float | Temperatura da CPU em °C |
| `ram_used` / `ram_total` | uint64 | Bytes usados/totais de RAM |
| `ram_percent` | int | Percentual de RAM usado |
| `ram_used_formatted` / `ram_total_formatted` | string | RAM formatada (MB/GB) |
| `disk_used` / `disk_total` | uint64 | Bytes usados/totais de disco |
| `disk_percent` | int | Percentual de disco usado |
| `disk_used_formatted` / `disk_total_formatted` | string | Disco formatado (MB/GB) |
| `extra_disk.name` | string | Apelido do disco adicional |
| `extra_disk.path` | string | Caminho monitorado |
| `extra_disk.mounted` | bool | `true` se o ponto de montagem está ativo |
| `extra_disk.used` / `extra_disk.total` | uint64 | Bytes usados/totais (0 quando não montado) |
| `extra_disk.percent` | int | Percentual usado (0 quando não montado) |
| `extra_disk.used_formatted` / `extra_disk.total_formatted` | string | Valores formatados (`0 B` quando não montado) |
| `hostname` | string | Nome do host |
| `timestamp` | int64 | Unix timestamp da coleta |

## 🔌 Disco adicional (USB externo)

Para monitorar um segundo disco (HD/SSD/pendrive USB), defina:

| Variável | Exemplo | Descrição |
| --- | --- | --- |
| `EXTRA_DISK_PATH` | `/host/root/media/usb` | **Ponto de montagem** do disco, como ele aparece **dentro do container** |
| `EXTRA_DISK_NAME` | `usb-backup` | Apelido usado nos nomes dos sensores no Home Assistant (se vazio, usa o nome da pasta) |

```yaml
environment:
  EXTRA_DISK_PATH: "/host/root/media/usb"
  EXTRA_DISK_NAME: "usb-backup"
```

Com isso o discovery cria, além dos sensores de disco já existentes:

- `usb-backup Used`, `usb-backup Total` e `usb-backup Percent` (sensor)
- `usb-backup Mounted` (binary_sensor: `ON` quando montado, `OFF` quando não)

**Verificação de montagem:** a cada amostragem o monitor confere se o caminho é
realmente um ponto de montagem ativo (comparando o `st_dev` com o diretório pai
e a lista de montagens do sistema). Se o disco estiver desconectado/desmontado,
as métricas são publicadas zeradas (`0`, `0 B`, `mounted: false`) — nunca o uso
do sistema de arquivos raiz onde o diretório de montagem fica.

### No Docker

O caminho precisa estar visível **dentro do container**. Com o volume
`/:/host/root:ro` já usado para o disco principal, use
`EXTRA_DISK_PATH=/host/root/media/usb`. Alternativamente, mapeie o ponto de
montagem diretamente:

```yaml
volumes:
  - /:/host/root:ro      # disco principal
  - /media/usb:/media/usb:ro   # disco extra
# e use EXTRA_DISK_PATH=/media/usb
```

> O container só enxerga montagens que já existiam quando ele foi iniciado:
> conecte o USB (ou garanta o mount no boot, via `fstab`) **antes** de subir o
> container. Se conectar depois, recrie o container
> (`docker compose up -d --force-recreate`).

## 🐳 Docker

### Arquiteturas suportadas

A imagem é **multi-arquitetura**:

| Arquitetura | Dispositivo |
| --- | --- |
| `linux/amd64` | PCs/notebooks x86_64 |
| `linux/arm64` | Orange Pi 4 Pro, Raspberry Pi 64-bit |
| `linux/arm/v7` | **Orange Pi PC Plus (Allwinner H3)** e demais ARM 32-bit |

Para buildar e publicar todas de uma vez, use o **buildx**:

```bash
docker buildx build --platform linux/amd64,linux/arm64,linux/arm/v7 \
  -t ghcr.io/seuanjo/go-monitor:latest --push .
```

DICA: se você builda/puxa a imagem **no próprio Orange Pi PC Plus**, o Docker já resolve automaticamente para `linux/arm/v7` — não precisa configurar nada.

### Dockerfile

Build em **multi-stage**:

1. **Builder** — compila um binário estático com `CGO_ENABLED=0` e `-ldflags="-s -w"`, usando `TARGETARCH`/`TARGETVARIANT` do buildx para a arquitetura correta
2. **Final** — imagem `scratch` mínima (~10MB), sem shell ou ferramentas

### docker-compose.yml

O container monta o sysfs e a raiz do host para coletar métricas reais:

```yaml
volumes:
  - /:/host/root:ro     # uso do disco
network_mode: host      # métricas refletem o host
```

> **ATENÇÃO**: o sysfs (`/sys`) é montado **automaticamente** pelo Docker no container, então a temperatura usa `SYSFS_ROOT=/sys` padrão e não precisa de volume extra. Se em modo `verbose` a temperatura vier `0`, use o diagnóstico abaixo.
>
> O uso da CPU é lido de `/proc/stat`, que o container enxerga do **host** (o Docker não isola esse arquivo), então não é necessário volume adicional.

## 🔍 Diagnóstico do sensor de temperatura no Orange Pi PC Plus

O Allwinner H3 expõe a temperatura via **zona térmica** do sysfs. O nome do tipo varia conforme o kernel:

| Kernel | Caminho esperado | `type` |
| --- | --- | --- |
| Mainline (Armbian) | `/sys/class/thermal/thermal_zone0/type` | `cpu-thermal` |
| BSP / kernel 4.x | `/sys/class/thermal/thermal_zone0/type` | `cpu` ou `soc` |

O monitor já busca `cpu-thermal`, `soc-thermal`, `cpu` e `soc`. Se a leitura vier `0`, rode no host:

```bash
cat /sys/class/thermal/thermal_zone*/type
cat /sys/class/thermal/thermal_zone*/temp
```

E então ajuste `SYSFS_ROOT`/zona no `docker-compose.yml` se necessário. Em modo `LOG_LEVEL=verbose` o monitor lista todas as zonas térmicas com tipo e temperatura — útil para depurar.

## 🏗️ Build para Orange Pi 4 Pro

O Orange Pi 4 Pro usa um SoC **RK3588S** (ARM64). O workflow do GitHub Actions (`build.yml`) gera e publica uma imagem `linux/arm64` no **GitHub Container Registry (GHCR)**.

Para rodar no Orange Pi:

```bash
docker pull ghcr.io/<seu-usuario>/go-monitor:latest
docker run -d \
  --name go-monitor \
  --network host \
  -e MQTT_BROKER="tcp://192.168.1.100:1883" \
  -e MQTT_USER="admin" \
  -e MQTT_PASSWORD="********" \
  -e MQTT_TOPIC="/homeassistant/go-monitor/metrics" \
  -e PUBLISH_INTERVAL="60" \
  -e LOG_LEVEL="error" \
  -v /sys:/host/sys:ro \
  -v /:/host/root:ro \
  ghcr.io/<seu-usuario>/go-monitor:latest
```

## 🧪 Testes

```bash
go test ./...
```

O teste valida que o uso da CPU retorna um valor entre 0–100%, que a leitura de temperatura da CPU retorna um valor dentro da faixa esperada (20–100°C) e que um disco extra não montado reporta métricas zeradas. Há também um teste de integração que sobe um broker MQTT local, derruba a conexão e confirma que o monitor reconecta e volta a publicar (use `go test -short ./...` para pular testes de rede).

## 📁 Estrutura do projeto

```text
.
├── .github/workflows/build.yml   # CI: build ARM64 + push GHCR
├── Dockerfile                    # Build multi-stage (scratch)
├── docker-compose.yml            # Orquestração do container
├── main.go                       # Código principal
├── main_test.go                  # Testes unitários
├── go.mod / go.sum               # Dependências Go
└── .dockerignore                 # Arquivos ignorados no build
```

## 🔧 Dependências

- [`eclipse/paho.mqtt.golang`](https://github.com/eclipse/paho.mqtt.golang) — cliente MQTT
- [`shirou/gopsutil`](https://github.com/shirou/gopsutil) — métricas de CPU, memória e disco

## 📄 Licença

Este projeto está sob a licença MIT. Veja o arquivo `LICENSE` para mais detalhes.
