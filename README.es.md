# <img src="docs/icon.svg" alt="" width="32" height="32"> dns-home

[English](README.md) · **Español**

Asigna nombres como `impresora.home.arpa` a los dispositivos de tu red doméstica. Usa una IP fija o registra la dirección MAC para que el nombre siga funcionando aunque cambie la IP. dns-home responde las consultas locales y reenvía las externas a tu proveedor de DNS.

Instálalo en una Raspberry Pi o una PC con Linux que esté siempre encendida. Administra tus dispositivos y servicios desde una interfaz web en español o inglés.

## Contenido

- [Inicio rápido](#inicio-rápido)
  - [1. Instala dns-home](#1-instala-dns-home)
  - [2. Crea la cuenta de administrador](#2-crea-la-cuenta-de-administrador)
  - [3. Prueba el servidor antes de cambiar el router](#3-prueba-el-servidor-antes-de-cambiar-el-router)
  - [4. Conecta tu red](#4-conecta-tu-red)
- [Dispositivos](#dispositivos)
  - [Dispositivos detectados](#dispositivos-detectados)
- [Servicios](#servicios)
- [Proveedores de DNS](#proveedores-de-dns)
- [Puertos](#puertos)
- [Mantenimiento](#mantenimiento)
  - [Actualizar](#actualizar)
  - [Recuperar el acceso de administrador](#recuperar-el-acceso-de-administrador)
  - [Desinstalar](#desinstalar)
- [Solución de problemas](#solución-de-problemas)
  - [macOS y VPN](#macos-y-vpn)
- [Desarrollo](#desarrollo)
  - [Ejecución local](#ejecución-local)
  - [Compilar desde el código fuente](#compilar-desde-el-código-fuente)
  - [Versiones para macOS y Windows](#versiones-para-macos-y-windows)

## Inicio rápido

Necesitas Linux con systemd (ARM, ARM64 o x86-64), acceso a la configuración DHCP de tu router y una aplicación de autenticación.

**Reserva una dirección IP para el servidor** en el router y desactiva la suspensión. Si puedes, conéctalo por cable Ethernet. Cuando los dispositivos usen dns-home, dependerán de este equipo para resolver nombres.

### 1. Instala dns-home

Ejecuta este comando en el servidor. Si otra aplicación usa el puerto 80 o 443, consulta primero la sección [Puertos](#puertos).

```sh
curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh
```

El instalador verifica la suma de comprobación de la descarga, instala `/usr/local/bin/dns-home` y configura un usuario dedicado, un servicio de systemd y un componente para instalar actualizaciones. Si es necesario, desactiva el servicio de escucha local de systemd-resolved para liberar el puerto 53.

### 2. Crea la cuenta de administrador

1. Desde la misma red, abre la URL que muestra el instalador, por ejemplo, `https://192.168.1.2:8443/setup`. Antes de continuar, comprueba que la huella SHA-256 del certificado autofirmado coincida con la que muestra el instalador.
2. Elige **Español** o **English**. Si tienes JavaScript activado, verás el cambio al instante. Pulsa **Continuar** para guardar el idioma de la interfaz, los registros y los mensajes de error para todos los usuarios. Puedes cambiarlo en **Configuración → Idioma**.
3. Crea una contraseña de al menos 12 caracteres, escanea el código QR con tu aplicación de autenticación e introduce el código de seis dígitos. Cada código se puede usar una sola vez.
4. Elige **Usar configuración rápida** para usar `home.arpa` y Quad9, o **Personalizada** para elegir el dominio y el [proveedor de DNS](#proveedores-de-dns).
5. Pulsa **Agregar mi primer dispositivo**. Conserva el nombre sugerido (`dns-home`) y la IP del servidor. Pulsa **Agregar dispositivo**.

### 3. Prueba el servidor antes de cambiar el router

Desde otra computadora, ejecuta los siguientes comandos con la IP del servidor, el nombre y el dominio que guardaste.

```sh
dig @192.168.1.2 dns-home.home.arpa +short
dig @192.168.1.2 example.com +short
```

El primer comando debe devolver la IP del servidor y el segundo, una dirección pública. Si alguno falla, consulta [Solución de problemas](#solución-de-problemas) antes de continuar.

### 4. Conecta tu red

En la **configuración DHCP** del router, introduce la IP de dns-home en **Servidor DNS**. Deja el DNS secundario en blanco, salvo que tengas otro servidor que conozca los mismos nombres locales. Los dispositivos pueden consultar cualquiera de los dos, por lo que un DNS público como secundario puede provocar fallos intermitentes.

Desconecta y vuelve a conectar un dispositivo para renovar su concesión DHCP. Comprueba que ya resuelve el nombre sin indicar el servidor.

```sh
dig dns-home.home.arpa +short
```

## Dispositivos

Abre **Dispositivos → Agregar dispositivo**. Escribe un nombre, por ejemplo `impresora`, y elige cómo identificar el equipo.

| Dirección | Ejemplo | Cuándo usarla |
| --- | --- | --- |
| IP | `192.168.1.20` | IP fija o reserva DHCP |
| MAC | `aa:bb:cc:dd:ee:ff` | IP variable en la misma red local |

Pulsa **Agregar dispositivo** para guardar. dns-home responde tanto a `impresora.home.arpa` como a `impresora`. Usa el nombre completo si tu equipo añade un dominio de búsqueda.

Selecciona el icono junto al nombre para sustituir la inicial por un icono de la galería o subir una imagen PNG, JPEG o GIF de hasta 2 MB.

### Dispositivos detectados

El número junto a **Agregar dispositivo** indica cuántos equipos nuevos se detectaron. **Ahora en tu red** muestra el último escaneo de la subred local del servidor (/24 o más pequeña). Con JavaScript activado, la página inicia otro escaneo al abrirse.

| Acción | Resultado |
| --- | --- |
| **Usar** | Rellena la dirección MAC y sugiere un nombre. Revisa los datos y pulsa **Agregar dispositivo** para guardarlos. |
| **Actualizar** | Vuelve a escanear sin perder los cambios del formulario. Si falla, conserva la lista anterior. |
| **Ignorar** | Oculta el dispositivo incluso después de reiniciar. Para recuperarlo, elige **Ignorados → Volver a mostrar**. |

**Sin nombre** indica que dns-home aún no ha recibido un nombre por mDNS o DHCP. Puedes volver a conectar el dispositivo o escribir un nombre.

**Dirección privada** indica que el dispositivo usa una MAC aleatoria para la conexión Wi-Fi. Si cambia, la MAC guardada dejará de coincidir. Elige una dirección estable para esa red.

## Servicios

Edita un dispositivo y agrega el nombre, el puerto y el protocolo en **Servicios**. Estos ejemplos usan una impresora llamada `k1c`.

| Nombre | Tipo | Puerto del dispositivo | Cómo conectarte |
| --- | --- | --- | --- |
| `moonraker` | HTTP | 7125 | `http://moonraker.k1c.home.arpa` |
| `panel` | HTTPS | 8443 | `https://panel.k1c.home.arpa` |
| `ssh` | SSH | 22 | `ssh -p 22 ssh.k1c.home.arpa` |

- **HTTP** usa el proxy del servidor en el puerto 80 y admite WebSockets.
- **HTTPS** usa el puerto 443. El cliente debe enviar el nombre del servidor (SNI) para que el proxy dirija la conexión. El dispositivo presenta su propio certificado.
- **Otros protocolos** se conectan directamente al dispositivo. Indica el puerto en tu aplicación.

Los servicios que pasan por el proxy ven la IP de dns-home. Revisa las reglas de acceso por IP del dispositivo. Si cambias el puerto de un proxy o lo desactivas, usa la URL que aparece en la tarjeta del dispositivo.

**Disponible** significa que el puerto aceptó una conexión TCP. Los servicios que solo usan UDP pueden aparecer como **Sin respuesta**. Puedes actualizar el estado del dispositivo o copiar sus datos para compartir las direcciones.

## Proveedores de DNS

La configuración rápida usa Quad9 (`9.9.9.9` y `149.112.112.112`). La personalizada también ofrece Google, Cloudflare, AdGuard o hasta cuatro direcciones de tu elección. **Probar velocidad** compara los proveedores desde tu servidor.

Usa dos direcciones del mismo proveedor para mantener el mismo filtrado. Si el primer servidor tarda o falla, dns-home puede consultar otro y usar la primera respuesta válida. Los nombres desconocidos dentro del dominio local devuelven `NXDOMAIN`.

Consulta los tiempos de respuesta y los fallos en **Configuración → Estado del DNS**. Las estadísticas se reinician con dns-home.

## Puertos

Permite el acceso desde tu red local solo a los puertos que necesites. Mantén privados el servicio DNS y la interfaz de administración.

| Puerto | Función | Opción de instalación |
| --- | --- | --- |
| 53 UDP/TCP | DNS | Fijo para el servicio instalado |
| 8443 TCP | Administración por HTTPS | `--https-addr :9443` para cambiarlo |
| 8080 TCP | Redirección a HTTPS | `--http-addr=` para desactivarla |
| 80 TCP | Proxy HTTP | `--proxy-addr=` para desactivarlo |
| 443 TCP | Proxy HTTPS | `--tls-proxy-addr=` para desactivarlo |
| 67 UDP | Detección pasiva de nombres por DHCP | Opcional. Si está ocupado, solo se usa mDNS. |

Para instalar sin los dos proxies, añade las opciones después de `sh -s --`.

```sh
curl -fsSL https://raw.githubusercontent.com/tecnologer/dns-home/main/install.sh | sudo sh -s -- --proxy-addr= --tls-proxy-addr=
```

Para modificar una instalación, vuelve a ejecutar `install` con **todas** las opciones que quieras conservar. Se reescribe la configuración del servicio y se mantienen la cuenta y los dispositivos. Este ejemplo mueve el proxy HTTP al puerto 8000 y desactiva la redirección.

```sh
sudo dns-home install --proxy-addr :8000 --http-addr=
```

Incluye el nuevo puerto en las URL de los servicios, por ejemplo, `http://moonraker.k1c.home.arpa:8000`.

## Mantenimiento

```sh
systemctl status dns-home
journalctl -u dns-home -f
sudo systemctl restart dns-home
```

Protege el acceso a `/var/lib/dns-home/`. Contiene `state.json` (dispositivos, configuración y credenciales de administrador), los iconos que subiste, el certificado TLS de la interfaz y su clave privada.

### Actualizar

En **Configuración**, pulsa **Buscar actualizaciones**. Si hay una versión nueva, la tarjeta de versión aparece al principio de la página. Pulsa **Actualizar a** seguido de la versión para iniciar la instalación. Si falta la unidad de actualización de systemd, usa la terminal.

```sh
dns-home update --check
sudo dns-home update
```

dns-home verifica la firma de la actualización y reinicia el servicio. Si el arranque falla, restaura la versión anterior. Vuelve a iniciar sesión después del reinicio.

### Recuperar el acceso de administrador

Si pierdes la contraseña o el acceso a tu aplicación de autenticación, limita el acceso al servidor a equipos de confianza durante la recuperación. Al eliminar la cuenta de administrador, la configuración inicial vuelve a estar disponible en la red local.

Con `jq` instalado, ejecuta lo siguiente en el servidor. El script crea una copia privada del estado original y conserva tus dispositivos.

```sh
sudo sh -eu <<'SH'
command -v jq >/dev/null
cd /var/lib/dns-home
systemctl stop dns-home
trap 'systemctl start dns-home' EXIT
umask 077
backup=$(mktemp state.backup.XXXXXX)
cp state.json "$backup"
echo "Copia de seguridad: $PWD/$backup"
tmp=$(mktemp state.new.XXXXXX)
jq -e 'del(.admin)' state.json > "$tmp"
chown dns-home:dns-home "$tmp"
mv "$tmp" state.json
SH
```

Abre `/setup` de inmediato y crea una cuenta nueva. El script intenta reiniciar el servicio incluso si falla la modificación del archivo.

### Desinstalar

**Primero restaura el DNS anterior en el router y renueva las concesiones DHCP de los dispositivos.** Después elige uno de estos comandos.

```sh
sudo dns-home uninstall          # conserva los dispositivos y la cuenta
sudo dns-home uninstall --purge  # también elimina los datos guardados
```

## Solución de problemas

Empieza por revisar los mensajes más recientes del servicio.

```sh
journalctl -u dns-home -n 30 --no-pager
```

| Problema | Qué revisar |
| --- | --- |
| Puerto ocupado | Sustituye 8080 por el puerto afectado en `sudo ss -lntup 'sport = :8080'`. Cambia el puerto de la otra aplicación o las [opciones de instalación](#puertos). |
| No abre la página de configuración | Comprueba la IP local del servidor, el puerto HTTPS y el cortafuegos. Usa una dirección de red privada. |
| Permiso denegado al ejecutar manualmente | Usa puertos altos y un directorio de datos independiente como se indica en [Desarrollo](#desarrollo). |
| Solo funcionan las consultas directas | Renueva la concesión DHCP, elimina los DNS públicos secundarios y revisa si la VPN o el navegador usan su propio DNS. |
| Un equipo no encuentra un dispositivo nuevo | Vacía la caché DNS del equipo o vuelve a conectarlo. Si registraste una MAC, comprueba que el dispositivo esté conectado y conserve esa dirección. |
| Las páginas tardan en cargar | Busca **Lento** o **No responde** en **Configuración → Estado del DNS**. Revisa la conexión del servidor. |

### macOS y VPN

Si `dig @192.168.1.2 dns-home.home.arpa` funciona pero las aplicaciones fallan, comprueba cómo resuelve el nombre macOS con `dscacheutil -q host -a name dns-home.home.arpa`.

Para enviar a dns-home solo las consultas del dominio local, adapta la IP y el dominio en los siguientes comandos. Revisa si el archivo ya existe antes de sobrescribirlo. Algunas VPN ignoran esta configuración.

```sh
sudo mkdir -p /etc/resolver
echo 'nameserver 192.168.1.2' | sudo tee /etc/resolver/home.arpa
sudo dscacheutil -flushcache
sudo killall -HUP mDNSResponder
```

Prefiere `home.arpa` en lugar de `.local`, que macOS utiliza para DNS multidifusión.

## Desarrollo

Usa la versión de Go indicada en [go.mod](go.mod). Para contribuir con una traducción, consulta [Cómo agregar un idioma](internal/i18n/README.md) (en inglés).

### Ejecución local

Desde la raíz del repositorio, ejecuta dns-home sin privilegios de administrador y con los proxies desactivados. Mantén privado el directorio `./tmp` porque contiene credenciales y claves TLS.

```sh
go run ./cmd/dns-home serve --state-dir ./tmp \
  --dns-addr 127.0.0.1:15353 --https-addr 127.0.0.1:18443 \
  --http-addr 127.0.0.1:18080 --proxy-addr= --tls-proxy-addr=
```

Abre <https://localhost:18443/setup>. Si usas el dominio predeterminado, prueba estas consultas en otra terminal.

```sh
dig @127.0.0.1 -p 15353 example.com
dig @127.0.0.1 -p 15353 nope.home.arpa  # NXDOMAIN hasta registrar el nombre
```

### Compilar desde el código fuente

```sh
go test -race ./...
golangci-lint run ./...
go build -o dns-home ./cmd/dns-home
```

Para compilar desde otro equipo para una Raspberry Pi, elige el comando correspondiente al sistema operativo de la Pi.

```sh
# 64 bits
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o dns-home ./cmd/dns-home

# 32 bits
GOOS=linux GOARCH=arm GOARM=6 CGO_ENABLED=0 go build -o dns-home ./cmd/dns-home
```

Copia el binario al servidor Linux y ejecuta allí `sudo ./dns-home install`.

### Versiones para macOS y Windows

Linux es la plataforma compatible. Las versiones experimentales para macOS y Windows aún no se han probado en equipos reales. Solo está disponible `serve`. Inicia el proceso manualmente y reemplaza el binario para actualizarlo.

```sh
# macOS con Apple silicon
sudo ./dns-home-darwin-arm64 serve --state-dir ~/dns-home
```

```powershell
# Windows x64, en una terminal de administrador
.\dns-home-windows-amd64.exe serve --state-dir C:\dns-home
```
