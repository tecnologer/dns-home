# PB-11: plan de diseño UI/UX del asistente de primera configuración

Fuente: BACKLOG.md (PB-11, decisiones T1 y T2), decisiones del dueño del 2026-12-07 (incluidas las finales sobre presets, Test speed, IP de la Pi, límite de contraseña, Skip setup, "Keep my saved settings" y "Go to devices") y el plan de implementación (`docs/pb-11/plan-implementacion.md`). Este documento cubre solo la experiencia: qué pantallas hay, qué dicen y cómo se comportan. El estado, la validación y el código son del plan de implementación. Las rutas, los parámetros y las etiquetas coinciden con ese plan.

El copy de las pantallas va en inglés, como el resto de la UI.

## 1. Usuario objetivo

- Alguien que instala dns-home en su Raspberry Pi siguiendo el README. Sabe copiar comandos y entrar a su router, pero no sabe qué es un "upstream", un "resolver" ni por qué `home.arpa`.
- Llega desde un portátil o un móvil de la misma red, justo después de aceptar el aviso del certificado autofirmado. Viene con poca paciencia: ya hizo varios pasos técnicos.
- Lo que quiere: "que funcione en mi casa" con el menor número de decisiones. Lo que teme: romper Internet en casa.
- Caso secundario: el dueño que borró `admin` de `state.json` para recuperar el acceso (README, "Forgot your password"). Ver 4.8.

Principio de diseño: cada decisión tiene una opción recomendada y basta un clic para aceptarla. El texto explica consecuencias ("bloquea sitios maliciosos") y no tecnología.

## 2. Flujo y navegación

### 2.1 Fases y rutas

Hay cuatro fases y las dos modalidades muestran el mismo total, así el progreso nunca cambia de denominador:

| Fase | Express | Custom | Rutas |
|---|---|---|---|
| 1. Account | contraseña y TOTP | igual | `/setup` |
| 2. Setup type | elige Express | elige Custom | `/setup/mode`, `POST /setup/express` |
| 3. DNS settings | se completa sola con los valores por defecto (aparece hecha) | Domain, DNS provider (con Test speed) y Review | `/setup/domain`, `/setup/upstreams`, `POST /setup/upstreams/test`, `/setup/review` |
| 4. First device | página guía y paso a Devices | igual | `/setup/device`, `POST /setup/finish` |
| (salida) | Skip setup, con confirmación | igual | `/setup/skip` |

```
/setup (público, sin admin)
   │ Create admin account → admin + sesión → /setup/mode?created=1
   ▼
/setup/mode ──[Use Express]───────────────────────────┐ (guarda home.arpa + Quad9)
   │ [Choose settings]                                │
   │ (Keep my saved settings…) ── solo si difieren ───┤
   ▼                                                  ▼
/setup/domain → /setup/upstreams ⟲ [Test speed]       │
                   ▼                                  │
              /setup/review ─[Save settings]─▶ /setup/device
                                                       │ [Add my first device | Go to devices] / [Skip for now]
                                                       ▼
                                    Devices (/?setup=complete|skipped)

Pie de cada /setup/* posterior a la cuenta: (Skip setup) → /setup/skip → [Skip setup] → /?setup=skipped
```

### 2.2 Indicador de progreso

- Va en la cabecera de cada pantalla posterior a la cuenta, con `{{define "setup-progress"}}` en `layout.html`.
- Es una `ol.progress` con las 4 fases. La actual lleva `aria-current="step"`, las anteriores una marca de hecho más el texto oculto `(done)`, y las siguientes van en gris.
- Debajo del `h1` va un texto que se lee aunque el usuario no se fije en la lista: `Step 3 of 4: DNS settings` y, en Custom, el subpaso: `Domain (1 of 3)`.
- En Express y con "Keep my saved settings", la fase 3 aparece hecha, con la etiqueta `Default` o `Kept` según el caso. En el paso 1 solo se muestra el texto `Step 1 of 4: Account`.

### 2.3 Botones y enlaces

- **Continue**: es siempre el primer botón de envío del formulario en el orden del DOM, para que Enter haga lo esperado (regla del CLAUDE.md).
- **Use recommended (…)**: es el segundo botón de envío. Hace que el servidor ignore lo escrito, use el valor por defecto y avance.
- **Test speed** (solo en DNS provider): es el tercer y último botón de envío, con `formaction` (4.4).
- **Back**: es un enlace GET al paso anterior que lleva en la query los valores ya confirmados, nunca un submit. Desde Domain, Back vuelve a `/setup/mode`.
- **Change** (en Review): son enlaces GET a Domain o DNS provider con los valores prellenados y `return=review`. Al pulsar Continue en ese paso, se vuelve directamente a Review.
- **Skip setup**: es un enlace discreto al pie de cada pantalla posterior a la cuenta. Lleva a una confirmación (4.7). Nunca es un `formaction`.
- Después de crear el admin no se vuelve a la fase 1. La cuenta queda como `Created` en el progreso y en Review.

### 2.4 Recargar, volver y abandonar

- Todas las pantallas se cargan por GET y todos los envíos por POST terminan en redirección (POST, redirect, GET), incluido Test speed. Recargar nunca reenvía un formulario ni repite una medición, y el botón Atrás del navegador muestra la pantalla anterior sin avisos de reenvío.
- Mientras se está en Custom, el dominio y el proveedor elegidos viajan en la URL. Recargar o usar Atrás conserva esas elecciones. Lo que estaba escrito y no se envió se pierde, como en cualquier formulario sin JS.
- Si se abre un paso sin los valores de los anteriores (por ejemplo, Review sin dominio), se redirige en silencio al primer paso que falta.
- **Abandono antes de crear el admin**: no se guarda nada. Al volver, `/setup` muestra un QR nuevo y el anterior deja de servir. El copy del error de código lo menciona (4.1).
- **Abandono después de crear el admin**: la configuración que ya existe es válida (los valores por defecto de T2 o lo ya guardado). El asistente queda pendiente y se retoma (2.5).
- **Asistente ya terminado**: cualquier `/setup/*` redirige a Devices.

### 2.5 Retomar el asistente

- Si el asistente está pendiente, el login lleva siempre a `/setup/mode?resumed=1`, no al paso en que se quedó.
- Esa pantalla muestra esta alerta en lugar del mensaje de cuenta creada:

  > **Welcome back. Setup isn't finished yet.** Pick how to continue: Express applies the default settings, Custom starts from what you've already saved.

- Custom sale prellenado con lo que ya está guardado, así que quien ya había avanzado solo tiene que pulsar Continue hasta el final.
- Si el dominio o los upstreams guardados no son los recomendados, aparece además el enlace "Keep my saved settings and go to the last step" (4.2), que lleva directamente a First device.
- No hay banners de "Continue setup" ni de "Skip setup" en Devices ni en Settings. Si el usuario se va a otra página a mitad del asistente, no se le bloquea, y lo retoma en el siguiente login.
- `GET /setup` con un admin ya creado:
  - sin sesión válida, responde 404 como hoy;
  - con sesión y el asistente pendiente, redirige a `/setup/mode`.

### 2.6 Marco visual

- Todas las pantallas del asistente usan el layout sin `Nav` (`main.center` con `.card.narrow`, logo y `h1` centrado), como el `/setup` actual. Así el usuario no se distrae y se nota que está dentro de algo.
- DNS provider tiene 5 opciones con sus cifras, así que usa `.card.narrow.wide` (480 px). Las demás pantallas mantienen los 400 px.
- Título de la pestaña: `Setup · <paso>`, que el layout convierte en `DNS-Home: Setup · DNS provider`.

## 3. Componentes de UI reutilizados y nuevos

Se reutilizan: `.card.narrow`, `.logo`, `.step`, `.hint`, `label` con `small`, `.btn.primary`, `.btn.ghost`, `.btn.block`, `.form-actions`, `.alert.error`, `.alert.ok`, `.qr`, `.secret`, `code`, `.pill.on` y `.pill.off` (ya usados para Up y Down en Devices), y el patrón de opciones con radio de `.choice`.

Nuevos (solo CSS en `style.css`, nada inline por la CSP):
- `.alert.warn`: aviso no bloqueante. `layout.html` lo pinta desde `Warning`, con `role="status"` y el prefijo `Heads up:`. PB-10 también lo usa.
- `.progress`: la lista de fases (2.2).
- `.option`: una tarjeta de radio con una primera línea (nombre e IPs), una línea de explicación y, a la derecha, el resultado de la medición. Se usa para los proveedores y para las dos tarjetas de modo.
- `.wide`: un modificador de `.narrow` a 480 px.

## 4. Pantallas, contenido y copy

En los bloques de copy, `[Botón]` es un botón y `(enlace)` es un enlace.

### 4.1 Paso 1: Account (`/setup`, pública)

Tiene la misma estructura y los mismos campos que hoy. Solo cambian el texto, los mensajes de error, el foco y el progreso.

```
[logo]
Set up dns-home
Step 1 of 4: Account
Create the admin account. You'll need an authenticator app on your phone
(Aegis, Google Authenticator, 1Password…).

(1) Choose a password
  Password                 <small>At least 12 characters.</small>
  Repeat password

(2) Scan with your authenticator
  [QR]
  Can't scan? Enter this key in the app: <code>SECRET</code>

(3) Confirm
  Code shown in the app    placeholder 123456
  <small>The 6 digits the app shows for "dns-home". They change every 30 seconds.</small>

[Create admin account]
```

Errores (se vuelve a mostrar la página con `role="alert"`, conservando el QR y la clave, como hoy). Los mensajes de contraseña se comparten con Settings (`checkNewPassword`):
- Contraseña corta: `Use at least 12 characters for the password.`
- Contraseña demasiado larga: `Use at most 1024 characters for the password.`
- No coinciden: `The two passwords don't match.`
- Código incorrecto: `That code didn't work. Make sure you scanned the QR code on this page (not an older one) and that your phone sets its time automatically, then enter the current code.`
- Las contraseñas nunca se devuelven al navegador. Bajo la alerta se añade: `For your security, enter the password again.` El foco y `aria-invalid` van al campo de contraseña o al de código, según el error.
- Si otro navegador creó el admin antes, se muestra la página de Sign in (409) con `Setup was already completed from another browser. Sign in to continue.`

Si va bien, se abre la sesión y se pasa a `/setup/mode?created=1`.

### 4.2 Paso 2: Setup type (`/setup/mode`)

```
Step 2 of 4: Setup type

[alert ok] Admin account created. Each authenticator code works only once:
if you sign in again right away, wait for the app to show a new code.
          (con ?resumed=1: la alerta "Welcome back…" de 2.5)

How do you want to set up DNS?

┌ Express (recommended) ─────────────────────────────────────────┐
│ Use the default settings: devices are named NAME.home.arpa     │
│ and other lookups go to Quad9, which blocks known malicious    │
│ sites.                                                         │
│ [Use Express]                                                  │
└────────────────────────────────────────────────────────────────┘
┌ Custom ────────────────────────────────────────────────────────┐
│ Choose the local domain and the DNS provider yourself (you can │
│ test their speed from this Pi), then review before saving.     │
│ [Choose settings]                                              │
└────────────────────────────────────────────────────────────────┘

(Keep my saved settings and go to the last step)      (solo si difieren)
Devices are named NAME.lan and lookups go to Google (8.8.8.8, 8.8.4.4).
                                          (con los valores guardados reales)

You can change everything later in Settings.
                                                    (Skip setup)
```

- El texto de la tarjeta Express es la explicación de una línea de lo que incluye. Las direcciones de Quad9 no se muestran aquí para no meter jerga.
- Hay un formulario por tarjeta, cada uno con un solo botón: Express es `POST /setup/express` y Custom es un `GET /setup/domain` (botón `.btn.ghost`).
- Al elegir Express se guardan `home.arpa` y `9.9.9.9, 149.112.112.112` y se pasa a First device sin medir nada. La tarjeta funciona como resumen de Express antes de guardar (PB-11 AC1).
- **"Keep my saved settings and go to the last step"** (decisión del dueño):
  - **Cuándo aparece:** solo si el dominio o los upstreams guardados no coinciden con los recomendados (`home.arpa` y Quad9). Ocurre al retomar tras un Custom ya guardado o al recuperar el admin. En una instalación nueva no aparece.
  - **Qué es:** un enlace GET a `/setup/device` que no guarda nada. Debajo lleva, en `.hint`, una línea con los valores que se conservan, con este formato: `Devices are named NAME.<domain> and lookups go to <preset name> (<IPs>).` Si la lista no coincide con ningún preset, se muestra `… lookups go to <IPs>.`
  - **Dónde va:** después de las dos tarjetas, para que Express y Custom sigan siendo las opciones principales y el enlace quede como alternativa visible para quien ya tiene su configuración.

### 4.3 Paso 3a, Custom: Domain (`/setup/domain`)

```
Step 3 of 4: DNS settings · Domain (1 of 3)

Name your home network
Every device you add gets a name under this domain, like
nas.home.arpa or printer.home.arpa.

Local domain   [home.arpa          ]
<small>home.arpa is reserved for home networks, so it never clashes with a
real website. Keep it unless you have a reason to change it.</small>

[Continue]  [Use recommended (home.arpa)]
(Back)                                              (Skip setup)
```

- El campo viene prellenado con lo que lleva la query o con lo guardado (`home.arpa` en una instalación nueva).
- La validación es la de Settings (`parseDNS`). Si falla, la página se vuelve a mostrar con `.alert.error`, lo escrito conservado, `aria-invalid="true"` y `autofocus` en el campo.
- **Avisos no bloqueantes** (`domainWarning`, el template añade `Heads up:`). Se muestran en Review, bajo el dominio, y en Settings tras guardar. Este paso no se detiene por ellos:
  - `.local`: `.local is used by Apple devices, printers and smart speakers to find each other (Bonjour/mDNS). Using it here can break that, and Macs may not resolve your names. home.arpa avoids the problem.`
  - Dominio público real: `example.com is a real internet domain. From this network, names under it will be answered by dns-home instead of the real site, and browsers may require HTTPS for some of them.` (con el dominio que escribió el usuario)
  - `home.arpa`, `lan`, `home`, `internal` y `corp` no generan aviso.

### 4.4 Paso 3b, Custom: DNS provider (`/setup/upstreams`)

#### Opciones (copy final)

El orden es fijo y nunca cambia según la velocidad. Las IPs se muestran sin `:53`.

| ID | Primera línea (label) | Segunda línea |
|---|---|---|
| `quad9` | `Quad9: 9.9.9.9, 149.112.112.112 (default)` | `Blocks known malicious sites (malware, phishing).` |
| `google` | `Google: 8.8.8.8, 8.8.4.4` | `No filtering: answers every name as it is.` |
| `cloudflare` | `Cloudflare: 1.1.1.1, 1.0.0.1` | `No filtering: answers every name as it is.` |
| `adguard` | `AdGuard: 94.140.14.14, 94.140.15.15` | `Blocks ads, trackers and known malicious sites. Some sites or apps may not work fully.` |
| `custom` | `Custom` + campo de texto | `Your own servers, comma separated. Use two addresses from the same provider. Your router is usually a slow choice.` |

Esta tabla sustituye la decisión D4-A anterior (solo Quad9 y Google, sin latencias).

#### Pantalla

```
Step 3 of 4: DNS settings · DNS provider (2 of 3)

Where should other lookups go?
Names that aren't your devices (google.com, netflix.com…) are looked up
by a public DNS provider.

(•) Quad9: 9.9.9.9, 149.112.112.112 (default)             43 ms
    Blocks known malicious sites (malware, phishing).
( ) Google: 8.8.8.8, 8.8.4.4                   31 ms [Fastest]
    No filtering: answers every name as it is.
( ) Cloudflare: 1.1.1.1, 1.0.0.1                          99 ms
    No filtering: answers every name as it is.
( ) AdGuard: 94.140.14.14, 94.140.15.15             [No response]
    Blocks ads, trackers and known malicious sites. Some sites or
    apps may not work fully.
( ) Custom
    [                                   ]
    Your own servers, comma separated. …

Measured from this Pi just now: typical time for one lookup.  (tras medir)
…

[Continue]  [Use recommended (Quad9)]

Not sure? [Test speed]
Checks how fast each provider answers from this Pi. Takes a few seconds.
(Back)                                              (Skip setup)
```

Antes de medir, la columna de la derecha y la línea "Measured…" no aparecen.

- Es un `fieldset` con `legend` ("Where should other lookups go?") y el radio `provider`. Se marca el preset que coincide con lo guardado o con la query, `custom` si no coincide ninguno, y Quad9 en una instalación nueva.
- Los presets envían su ID y nunca direcciones, así que no pueden mezclarse (PB-11 AC2).
- El campo `custom_upstreams` va dentro de su opción y siempre está visible. Manda el radio: si hay un preset marcado, el campo se ignora. Con JS, escribir en el campo marca Custom.
- Errores al pulsar Continue (validación de `parseDNS`):
  - Custom marcado y campo vacío: `Enter at least one server address, or pick a provider.`
  - Dirección inválida: el mensaje de validación. Se conserva lo escrito, el radio sigue en Custom y el foco va al campo.

#### Test speed

**Dónde va y la regla de Enter.** Es el tercer y último submit del formulario del paso, `<button formaction="/setup/upstreams/test" class="btn ghost">`. Visualmente va en una línea propia, debajo de Continue y Use recommended, precedido de "Not sure?". Enter sigue activando Continue. Va en el mismo formulario porque así la medición incluye las direcciones Custom recién escritas y conserva el radio marcado, cosa que un formulario propio no puede hacer sin JS. No es destructivo, así que no choca con la regla del CLAUDE.md sobre `formaction`.

**Qué se mide (resumen para el usuario).** Internamente se mezclan nombres populares y nombres nuevos (ver el plan de implementación), pero se muestra **una sola cifra por proveedor**: la mediana en ms de sus dos direcciones. Se miden los 4 presets y, si el campo Custom tiene direcciones válidas, también Custom (como máximo, sus 4 primeras direcciones).

**Mientras se mide.** Sin JS, el navegador muestra su indicador de carga normal durante unos 3 segundos como mucho, y la página vuelve con los resultados. Con JS, que es opcional, no cambia nada: ninguna medición se lanza desde JS.

**Copy de las cifras** (a la derecha de cada opción, dentro de su `label`):

| Caso | Se muestra |
|---|---|
| Respondió | `43 ms` (ms enteros, en `code`) |
| El más rápido de los que respondieron | `31 ms` y `.pill.on` `Fastest`. Si hay empate al milisegundo, lo llevan todos los empatados. |
| Respondió solo parte de las consultas | `43 ms` y debajo, en `.hint`: `Some lookups didn't answer.` |
| No respondió ninguna consulta | `.pill.off` `No response` |
| Custom vacío o inválido | nada (y, si es inválido, el error del campo) |

**Línea de contexto** (debajo de la lista, `.hint`, `role="status"`):

> Measured from this Pi just now: typical time for one lookup, using both popular and never-visited names. It changes with the time of day and your connection, and a difference of a few tens of milliseconds isn't noticeable when browsing.

- Si los resultados son de una medición anterior (se reutiliza durante 15 s, o al recargar la página), `just now` pasa a `40 s ago`, `2 min ago`, etc. Pasados 5 minutos, los resultados ya no se muestran.
- Pulsar Test speed dentro de los 15 s siguientes a una medición muestra la misma medición con su antigüedad, sin mensaje adicional.

**Otros mensajes:**
- Custom con más de 4 direcciones: `.hint` bajo el campo: `Only the first 4 custom addresses were tested.`
- Custom inválido al pulsar Test speed: se miden solo los presets y el campo muestra su error de validación, sin bloquear los resultados.
- Nadie respondió: `.alert.error`: `None of the providers answered from this Pi. Check that the Pi is connected to the internet, then try again.` La selección no cambia.

**No cambiar la elección del usuario:**
- Medir nunca cambia el radio marcado. Si Quad9 estaba marcado y Google sale más rápido, Quad9 sigue marcado: `Fastest` solo informa.
- `(default)` sigue en Quad9 y `Use recommended (Quad9)` sigue aplicando Quad9, salga lo que salga.
- Para quedarse con otro proveedor, el usuario marca su radio y pulsa Continue.
- Los resultados solo aparecen en esta pantalla. No pasan a Review ni se guardan.

### 4.5 Paso 3c, Custom: Review (`/setup/review`)

```
Step 3 of 4: DNS settings · Review (3 of 3)

Check your settings
Nothing is saved until you press Save settings.

Admin account   Created, with two-factor sign-in
Local domain    home.arpa                                   (Change)
                Devices answer as NAME.home.arpa
                [warn] Heads up: … (solo si domainWarning devuelve algo)
DNS provider    Quad9: 9.9.9.9, 149.112.112.112             (Change)
                Blocks known malicious sites (malware, phishing).

You can change all of this later in Settings.

[Save settings]
(Back)                                              (Skip setup)
```

- Es una lista de definiciones (`dl`). `Change` lleva al paso con `return=review`, así que al pulsar Continue se vuelve aquí.
- El proveedor se muestra con la misma primera y segunda línea del preset que coincide (`presetFor`). Si no coincide ninguno, se muestra `Custom: <direcciones>`.
- `Save settings` guarda y lleva a `/setup/device` con la alerta `Settings saved.`
- Si falla la validación al guardar (por campos ocultos manipulados), se redirige al paso afectado con su error.

### 4.6 Paso 4: First device (`/setup/device`)

Es una página que solo guía. El formulario de alta está en Devices, que ya lo abre cuando no hay dispositivos.

```
Step 4 of 4: First device

[alert ok] Settings saved: devices are named NAME.home.arpa and other
lookups go to Quad9.          (Express; Custom: "Settings saved."; Keep: ninguna)

Point your network at dns-home
For your devices to use these names, set your router's DNS server to
this Pi:  <code>192.168.1.2</code>
Leave the second DNS server empty, or set it to the same address.
A public one like 8.8.8.8 there would make your names fail at random.
Devices pick up the change when they reconnect to Wi-Fi.

Then add your first device                    (solo si no hay dispositivos)
Next you'll give a device a name, like nas, and its IP or MAC address.
It will answer as nas.home.arpa. You'll find both in your router's list
of connected devices.

[Add my first device]          (si ya hay dispositivos: [Go to devices])
[Skip for now]                 (solo si no hay dispositivos)
```

- **IP de la Pi**: se toma del Host de la URL.
  - Si el Host es una IPv4 privada, se muestra tal cual en `code`.
  - Si es un nombre (por ejemplo `raspberrypi.local`), `localhost`, una dirección de loopback o IPv6, el texto pasa a: `For your devices to use these names, set your router's DNS server to this Pi's IP address (the one in the setup link that install printed).`
  - Nunca se le pide al usuario que ponga `127.0.0.1` en el router.
- El dominio del ejemplo es el guardado.
- **Sin dispositivos:** `Add my first device` (`result=complete`) y `Skip for now` (`.btn.ghost`, en su propio formulario, también `result=complete`: el DNS ya está guardado y solo se salta el alta, así que Devices muestra "Setup complete"; decisión del dueño) envían a `POST /setup/finish`. Los dos terminan el asistente y llevan a Devices, que abre el formulario de alta.
- **Con dispositivos** (decisión del dueño, típico al recuperar el admin): el botón primario es `Go to devices` (`result=complete`). La sección "Then add your first device" y `Skip for now` no se muestran, porque no habría nada que saltar. El consejo del router se mantiene.
- El mensaje que se ve en Devices (`?setup=`):
  - `complete`: `Setup complete. Add devices here whenever you're ready.` Con dispositivos: `Setup complete.`
  - `skipped`: `Setup skipped. Change the domain or DNS provider anytime in Settings.`

### 4.7 Skip setup (`/setup/skip`)

Es una confirmación con el mismo marco (sin JS no hay diálogo):

```
Skip the rest of setup?
Your admin account is ready. Anything you haven't saved in setup is
discarded, and dns-home keeps its current settings: devices named
NAME.home.arpa, lookups sent to Quad9 (9.9.9.9, 149.112.112.112).
You can change them anytime in Settings.

[Skip setup]   (Back to setup)
```

- El texto muestra los valores vigentes reales, que en una instalación nueva son los de por defecto.
- `Skip setup` es el único submit (`POST /setup/finish`, `result=skipped`) y lleva a Devices con el mensaje `skipped`.
- `Back to setup` vuelve a `/setup/mode`.

### 4.8 Recuperación borrando `admin`

No tiene un trato especial: el asistente corre completo y Express aplica los valores por defecto.

Riesgo aceptado: quien recupera el acceso y pulsa Express pierde su dominio y sus upstreams. Para conservarlos tiene tres opciones visibles en Setup type:
- el enlace "Keep my saved settings and go to the last step", que aparece justo porque sus valores difieren de los recomendados;
- Custom, que sale prellenado;
- Skip setup.

Los dispositivos no se tocan en ningún caso, y First device le muestra `Go to devices`.

## 5. Explicar sin jerga

| Concepto | Cómo se dice | Qué se evita |
|---|---|---|
| Dominio local | "Name your home network", "every device gets a name under this domain, like nas.home.arpa" | "zona", "TLD", "FQDN", "apex" |
| Por qué home.arpa | "reserved for home networks, so it never clashes with a real website" | citar RFC 8375 |
| `.local` | "used by Apple devices, printers and smart speakers to find each other" | "mDNS" a secas (va entre paréntesis como pista) |
| Upstreams | "Where should other lookups go?", "a public DNS provider" | "upstream", "forwarder", "resolver" |
| Filtrado | "Blocks known malicious sites", "No filtering: answers every name as it is", "Blocks ads, trackers…" | "threat intelligence", "RPZ", "DNSSEC" |
| Velocidad | "typical time for one lookup", "Fastest", "No response" | "mediana", "p50", "RTT", "ping", "cached", "cold" |
| Límites de la medición | "Measured from this Pi just now", "isn't noticeable when browsing" | prometer que el más rápido "es mejor" |
| Router como DNS secundario | "would make your names fail at random" | explicar la elección aleatoria del cliente |

La ayuda del campo de upstreams de Settings (PB-07 AC2) usa los mismos nombres de proveedor y las mismas líneas de filtrado.

## 6. Accesibilidad y funcionamiento sin JavaScript

Sin JS (PB-11 AC5):
- Cada paso es un formulario HTML normal con POST, redirect y GET. Back, Change, Keep my saved settings y Skip setup son enlaces. No hay nada que dependa de `app.js`.
- Test speed funciona igual sin JS: la página vuelve con los resultados.
- Todas las opciones y el campo Custom están siempre visibles.
- Los botones que terminan el asistente van en su propio formulario. El único `formaction` es Test speed, que no cambia nada guardado y es el último submit.
- Mejora opcional con JS: marcar Custom al escribir en su campo.

Accesibilidad:
- Un `h1` por pantalla y `Step N of 4` en texto.
- La `ol.progress` lleva `aria-label="Setup progress"`, el paso actual `aria-current="step"` y los pasos hechos el texto `(done)` en `.sr`.
- Los radios van en `fieldset` con `legend`. La explicación de cada opción y su cifra (`43 ms`, `Fastest`, `No response`) están dentro de su `label`, para que se lean junto al nombre.
- `Fastest` y `No response` son texto, no solo color.
- Errores: `.alert.error` con `role="alert"`, más `aria-invalid="true"` y `aria-describedby` en el campo, y `autofocus` en el campo afectado.
- `.alert.warn` y la línea de la medición llevan `role="status"`.
- El QR conserva su `alt` y la clave en texto como alternativa. El campo del código mantiene `inputmode="numeric"` y `autocomplete="one-time-code"`.
- Los colores salen de los tokens existentes. `.alert.warn` necesita contraste AA en tema claro y oscuro. El foco visible es el `:focus-visible` actual.
- Todo se puede hacer con teclado y Enter siempre activa la acción principal.
- Móvil: ancho de 360 px sin scroll horizontal. Con poco ancho, la cifra pasa a una línea propia bajo el nombre del proveedor.

## 7. Criterios de aceptación de UX (verificables)

1. Instalación nueva por Express: de `/setup` a Devices hay exactamente 3 envíos (cuenta, Use Express y Add my first device), el estado final tiene `home.arpa` y `9.9.9.9, 149.112.112.112`, y Devices muestra el formulario de alta abierto con `Setup complete…`.
2. Cada pantalla posterior a la cuenta muestra `Step N of 4` en texto y una lista de 4 fases con exactamente una marcada `aria-current="step"`.
3. Domain y DNS provider tienen `Use recommended (…)`, que guarda el valor por defecto en un clic, aunque el campo se haya editado o la medición haya dado otro proveedor como el más rápido.
4. En cada paso, Enter en un campo activa Continue o la acción principal, nunca Use recommended, Test speed ni Skip.
5. Con JavaScript desactivado se pueden completar los dos modos, incluidos Back, Change, Test speed, Keep my saved settings, Skip setup y Skip for now.
6. Recargar cualquier pantalla del asistente no reenvía datos ni repite la medición. El botón Atrás del navegador muestra el paso anterior con sus valores.
7. Antes de `Save settings` no se ha guardado nada en Custom. Después, Settings muestra exactamente lo revisado. `Change` en Review vuelve a Review tras Continue.
8. Si se crea el admin, se cierra el navegador y se vuelve a entrar, el login lleva a Setup type con "Welcome back. Setup isn't finished yet." y Custom prellenado.
9. "Keep my saved settings and go to the last step" aparece en Setup type solo cuando el dominio o los upstreams guardados difieren de `home.arpa` y Quad9, muestra los valores que conserva, lleva a First device y no cambia el estado.
10. Devices y Settings nunca muestran avisos de asistente pendiente.
11. Después de finish o de Skip setup, el login lleva a Devices y `/setup/*` redirige a Devices.
12. Un dominio `.local` o con TLD público (por ejemplo `example.com`) se guarda y muestra `Heads up:` en Review y en Settings tras guardar. `home.arpa`, `lan`, `home` e `internal` no muestran aviso.
13. DNS provider lista, en este orden, `Quad9: 9.9.9.9, 149.112.112.112 (default)`, `Google: 8.8.8.8, 8.8.4.4`, `Cloudflare: 1.1.1.1, 1.0.0.1`, `AdGuard: 94.140.14.14, 94.140.15.15` y `Custom`, cada uno con su línea de filtrado. Quad9 viene marcado por defecto y ningún preset produce una lista con varios proveedores.
14. Test speed devuelve la página en 3 s o menos con una sola cifra en ms por proveedor que respondió, `Fastest` en el más rápido, `No response` en los que no respondieron y la línea "Measured from this Pi…".
15. Después de Test speed, el radio marcado y lo escrito en Custom son los mismos que antes.
16. Una entrada inválida en Domain o DNS provider (con Continue) muestra un error que dice cómo corregirla, conserva lo escrito y pone el foco en el campo. La misma entrada también se rechaza en Settings.
17. Un error de contraseña o de código en el paso 1 conserva el mismo QR y la misma clave, no rellena las contraseñas y explica la causa probable. El máximo anunciado es 1024 caracteres.
18. Tras crear el admin se avisa de que cada código solo sirve una vez.
19. First device muestra el Host de la URL como DNS del router cuando es una IPv4 privada, y el texto genérico si es un nombre, `localhost`, loopback o IPv6. Incluye el consejo de no poner un DNS secundario público.
20. First device sin dispositivos muestra `Add my first device` y `Skip for now`. Con al menos un dispositivo muestra solo `Go to devices` como botón primario.
21. `/setup` sigue respondiendo solo sin admin y solo a IPs privadas, de loopback o link-local. Con admin y sin sesión, responde 404.
22. Todas las pantallas se pueden usar a 360 px de ancho en tema claro y oscuro, y `.alert.warn` cumple contraste AA en ambos.

## 8. Fuera del primer corte

- **Test speed en Settings: no en este corte.** Settings no tiene selector de proveedor (PB-07 AC3) y PB-05 muestra allí la latencia real del tráfico, que es mejor señal que una prueba puntual. Si se añade después, reutiliza la misma medición y el mismo copy de cifras.
- Más presets (por ejemplo, Cloudflare con filtrado o filtros familiares) o reordenarlos por velocidad.
- Mostrar dos cifras (populares y nuevas), historial o resultados en Review.
- Medir en vivo con JS.
- Un estado vacío permanente en Devices con el consejo del router.
- Comprobar que el router ya apunta a la Pi.
- Retomar en el paso exacto en que se dejó, o volver a lanzar el asistente desde Settings.
- Traducción de la UI.
- Una guía de reserva DHCP o de verificación de la huella del certificado dentro de la UI: siguen en el README.

## 9. Diferencias con el plan de implementación

Sin diferencias. Las anteriores (presets con AdGuard, una sola cifra en la medición, IP de la Pi desde el Host de la URL) ya están resueltas en el plan de implementación. Los tres puntos de la última ronda (Skip setup global, "Keep my saved settings" y "Go to devices") son decisiones del dueño que el arquitecto aplica en paralelo.
