## Purpose

Flujo de release del proyecto: el merge de una rama `release/v*` a `main` compila distribuciones binarias cross-platform en un zip autocontenido con checksums, publica la imagen OCI versionada y crea un GitHub Release en draft con el tag de la versión, que el mantenedor publica manualmente.

## Requirements

### Requirement: Gate de release por merge

El flujo de release DEBE ejecutarse únicamente cuando un PR hacia `main` cuya rama origen sea `release/v*` es **mergeado**. Un PR cerrado sin merge NO DEBE generar ninguna imagen ni distribución. Un PR mergeado desde una rama que no sea `release/*` NO DEBE generar ninguna imagen ni distribución.

#### Scenario: Merge de release
- **WHEN** un PR de `release/v1.2.0` a `main` es mergeado
- **THEN** se compilan las distribuciones, se publica la imagen OCI y se crea el release draft con tag `v1.2.0`

#### Scenario: Cerrado sin merge
- **WHEN** un PR de `release/v1.2.0` a `main` es cerrado sin mergear
- **THEN** no se genera imagen, ni distribución, ni release

#### Scenario: Merge desde otra rama
- **WHEN** un PR desde una rama que no empieza con `release/` es mergeado a `main`
- **THEN** no se genera imagen, ni distribución, ni release

### Requirement: Distribuciones cross-platform en zip autocontenido
El flujo DEBE compilar el binario para seis objetivos — `linux/amd64`, `linux/arm64`, `darwin/amd64` (Intel pre-Apple Silicon), `darwin/arm64`, `windows/amd64` y `windows/arm64` — y empaquetarlos en UN zip donde cada carpeta por sistema operativo y arquitectura contenga **únicamente el binario** (con extensión `.exe` en Windows) — el contrato de endpoints y los prompts van embebidos en el binario via `//go:embed` (`internal/config/api.resources.yaml` y `internal/prompts/prompts.yaml`), no como archivos separados. El zip DEBE incluir un `SHA256SUMS.txt` con los checksums de todos los binarios.

#### Scenario: Zip completo
- **WHEN** el flujo de release corre para una versión
- **THEN** el zip contiene las seis carpetas os/arch, cada una con solo su binario, y el `SHA256SUMS.txt` cubre los seis binarios; ninguna carpeta contiene `config/api.resources.yaml`

#### Scenario: Distribución ejecutable tras extraer
- **WHEN** un usuario extrae una carpeta (p.ej. `linux/amd64/`) y mueve el binario a otra carpeta sin `config/` y lo ejecuta
- **THEN** el server arranca correctamente usando el contrato y prompts embebidos, sin requerir `config/api.resources.yaml` en el filesystem

#### Scenario: Zip sin config redundante
- **WHEN** se inspecciona `dist.zip` tras `scripts/build-dist.sh`
- **THEN** no existe ningún archivo `config/api.resources.yaml` dentro del zip

### Requirement: Release draft versionado

El flujo DEBE crear un GitHub Release en estado **draft** con el tag `v<version>` (la versión extraída de la rama `release/v<version>`) y el zip como asset, sin publicarlo — la publicación la hace el mantenedor manualmente. La versión DEBE derivarse del nombre de la rama; el dispatch manual DEBE pedir la versión como input.

#### Scenario: Draft creado
- **WHEN** un PR de `release/v1.2.0` es mergeado
- **THEN** existe un release draft con tag `v1.2.0` y el zip adjunto, no publicado

#### Scenario: Tag preexistente
- **WHEN** el tag `v1.2.0` ya tiene un release draft (re-ejecución)
- **THEN** el draft previo se reemplaza con el nuevo (sin fallar el flujo)

#### Scenario: Dispatch manual
- **WHEN** el workflow se dispara manualmente
- **THEN** solicita la versión como input y la usa en lugar del nombre de rama

#### Scenario: Release solo con pipeline verde
- **WHEN** el job de distribuciones o el job de la imagen OCI fallan
- **THEN** NO se crea el release draft (el job de release depende de ambos)

### Requirement: Versión de distribuciones derivada del SSOT
El flujo de release SHALL derivar la versión de las distribuciones cross-platform (`dist.zip`) y de la imagen OCI exclusivamente del SSOT (`VERSION` / rama `release/v*` / input `workflow_dispatch`), inyectada por `ldflags` en cada binario compilado. Ningún binario dentro de `dist.zip` SHALL contener una versión distinta al tag del release.

#### Scenario: Distribuciones embeben versión correcta
- **WHEN** el job `dist` compila con `scripts/build-dist.sh 1.2.0`
- **THEN** cada uno de los seis binarios en `dist.zip` reporta `1.2.0` vía `initialize` y `SHA256SUMS.txt` corresponde a esos binarios versionados

#### Scenario: Tag OCI coincide con versión del binario
- **WHEN** el job `docker` publica `ghcr.io/owner/repo:1.2.0`
- **THEN** el binario dentro de esa imagen reporta `1.2.0` (no `0.1.0` stale ni `dev`)

### Requirement: Verificación previa a la publicación
El workflow de release DEBE ejecutar los tests, vet y el escaneo de vulnerabilidades de CI antes de publicar la imagen o las distribuciones.

#### Scenario: Un test falla
- **WHEN** un test falla en el workflow de release
- **THEN** no se publica ninguna imagen ni se crea el release
