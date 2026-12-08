# PB-11: plan de implementación (arquitectura y código)

Este plan cubre cómo se implementa el asistente de primer arranque. El copy, las fases, el progreso y las clases CSS salen de `docs/pb-11/plan-diseno-ux.md` (el plan del PO). Cuando aquí se cita un texto visible, es el del PO, y si el PO lo cambia, manda su documento.

## 1. Decisiones del dueño (entrada)

| # | Decisión |
|---|---|
| O1 | El admin se crea y se abre la sesión en el paso 1, como hoy. |
| O2 | El asistente se retoma con `State.SetupPending` (ver 2.3). Tras el login se va siempre a `/setup/mode`, con Custom prellenado. Devices y Settings no muestran banners. |
| O3 | Tras crear el admin se elige modo: **Express** (`home.arpa` + Quad9, sin pasos intermedios) o **Custom** (Domain, DNS provider, Review). |
| O4 | El aviso de dominio no bloquea (`.local` y dominios públicos reales) y aparece en Review **y** en Settings al guardar. La validación de Settings no cambia. |
| O5 | First device solo guía: explica el DNS del router y lleva a Devices con el alta abierta. "Skip for now" también termina el asistente. |
| O6 | Recuperación borrando `admin`: no hay caso especial. El asistente corre y Express aplica los valores por defecto. |
| O7 | PB-07 es el primer paso: el default Quad9 sale de una función de presets en `store`. TOTP como hoy. Settings sigue con texto libre y comparte la validación. Las listas mezcladas quedan para PB-10. |
| O8 | Presets: Quad9 (default), Google, Cloudflare y AdGuard, más Custom. Cada opción muestra su nombre y sus IPs. |
| O9 | Test speed muestra una sola cifra por proveedor (la mediana en ms), marca `Fastest` en el más rápido y `No response` en el que no contesta. Tiene límites contra abuso y usa PRG. |
| O10 | La IP de la Pi en First device sale del Host de la URL. Si el Host es un nombre, `localhost` o una dirección de loopback, se muestra un texto genérico. |
| O11 | Hay un enlace "Skip setup" en cada paso posterior a la cuenta, con confirmación. Devices muestra `?setup=complete\|skipped` al terminar o al saltar el asistente. Los enlaces "Edit" de Review vuelven al resumen. |
| O12 | Las etiquetas, el copy, las fases, el progreso y las clases `.alert.warn`, `.progress` y `.option` son las del PO. |

## 2. Diseño

### 2.1 Fases, pantallas y rutas

```
GET/POST /setup               F1 Account (sin sesión; solo sin admin; solo IP privada)   [existe]
   | crea admin + SetupPending=true + sesión -> 303 /setup/mode?created=1
   v
GET  /setup/mode              F2 Setup type: form "Use Express" (POST) + enlace "Choose settings"
POST /setup/express  -------------------------------------------+ guarda defaults -> /setup/device?saved=express
GET/POST /setup/domain        F3 Domain (1 of 3)                |
GET/POST /setup/upstreams     F3 DNS provider (2 of 3)          |
POST /setup/upstreams/test    Test speed -> 303 /setup/upstreams?...&speed=...
GET/POST /setup/review        F3 Review (3 of 3); POST guarda --+ -> /setup/device?saved=custom
                                                                v
GET  /setup/device            F4 First device (solo guía)
GET  /setup/skip              confirmación "Skip the rest of setup?" (valores vigentes reales)
POST /setup/finish            SetupPending=false; result=complete|skipped -> 303 /?setup=<result>
```

Reglas comunes:

- **Guardas.** Todas las rutas `/setup/*` pasan por `web.auth(web.wizard(handler))`.
  - `auth` (ya existe) exige admin y una sesión válida.
  - `wizard` (nuevo) exige que la IP sea privada (con `localClient(req) bool`, que se extrae de `setupAllowed`) y que `SetupPending` esté activo. Si el asistente ya terminó, responde 303 a `/`.
- **`GET /setup` con admin** sigue dando 404, como hoy.
- **Pasos fuera de orden.** Si un GET recibe en la query valores que faltan o no validan (por ejemplo `/setup/review` sin `domain`), redirige en silencio al primer paso Custom que no los tenga válidos.
- **POST de Review inválido.** Si los campos ocultos vienen manipulados, se vuelve a pintar Review con 400, el error y el enlace "Edit" al dato afectado.
- **"Edit" desde Review.** Los enlaces llevan `return=review`, que viaja como campo oculto. Cuando el POST de Domain o de DNS provider valida, vuelve a `/setup/review` con los valores nuevos en lugar de pasar al paso siguiente. Sin `return`, avanza normal.
- **"Keep my saved settings and go to the last step".** Enlace en `/setup/mode` hacia `/setup/device`. Solo aparece cuando el dominio o los upstreams guardados no son los defaults.
- **"Skip setup".** Enlace discreto al pie de cada paso posterior a la cuenta (mode, domain, upstreams, review, device) que lleva a `GET /setup/skip`.
  - Esa página de confirmación muestra los valores vigentes reales (`Snapshot()`), un único submit "Skip setup" (`POST /setup/finish`, `result=skipped`) y el enlace "Back to setup" a `/setup/mode`.
  - Nunca es un `formaction`.

### 2.2 Estado del asistente entre pasos (sin JS)

- **Persistido** en `state.json`:
  - el admin (F1);
  - el dominio y los upstreams, al usar Express o al pulsar Save en Review;
  - `SetupPending`.
- **En tránsito** (Custom, antes de Save):
  - `domain`, `provider`, `upstreams` y `return` viajan en la query de los GET y en campos ocultos de los POST.
  - Los resultados de Test speed viajan en la query (`speed`, ver 2.9).
  - Nada de esto es secreto, y ya están puestas `Cache-Control: no-store` y `Referrer-Policy: no-referrer`.
  - Cada POST vuelve a validar los valores, así que manipular un campo oculto nunca se salta la validación.
- **PRG.** El POST valida:
  - Si falla, vuelve a pintar la página con 400, el error y lo escrito conservado.
  - Si pasa, responde 303 al GET siguiente con los valores normalizados.

  Recargar nunca reenvía un formulario ni repite una medición.
- **Alternativas descartadas:**
  - Estado en memoria por sesión: se pierde con un reinicio, necesita limpieza, y los datos no son secretos.
  - Cookie firmada: obliga a gestionar una clave para datos que son públicos.

### 2.3 Persistencia, final y retomar

- **`State.SetupPending bool`** (`json:"setup_pending,omitempty"`):
  - Un `state.json` antiguo no tiene el campo, así que lee `false` y cuenta como asistente terminado. No hace falta código de migración.
  - `setupPost` lo pone a `true` en el mismo `store.Update` que crea el admin.
  - Solo `POST /setup/finish` lo pone a `false`.
- **Quién llama a `POST /setup/finish`:**

  | Origen | `result` | Destino |
  |---|---|---|
  | "Add my first device" / "Go to devices" | `complete` | `/?setup=complete` |
  | "Skip for now" (First device) | `complete` | `/?setup=complete` |
  | "Skip setup" (confirmación) | `skipped` | `/?setup=skipped` |

  "Skip for now" cuenta como `complete` porque, al llegar a First device, el DNS ya quedó guardado y lo único que se salta es el alta del dispositivo. Un `result` desconocido se trata como `complete`.
- **Express y Save de Review** guardan dominio y upstreams con `saveDNS` (2.7). No terminan el asistente.
- **Retomar.**
  - `loginPost` redirige a `/setup/mode?resumed=1` si el asistente está pendiente, y a `/` si no.
  - `created=1` muestra la alerta "Admin account created…". `resumed=1` muestra "Welcome back…".
  - Custom sale prellenado desde `Snapshot()`.
- **Recuperación sin admin (O6).** Sigue el mismo flujo. Express sobrescribe dominio y upstreams. Los dispositivos no se tocan.

### 2.4 Concurrencia y abandono

| Caso | Comportamiento |
|---|---|
| Dos navegadores en F1 | `store.Update` rechaza el segundo admin. Se pinta `login.html` con 409 y `Msg` `Setup was already completed from another browser. Sign in to continue.` |
| Dos pestañas del mismo admin | Gana el último Save. Si la otra pestaña ya terminó o saltó el asistente, el siguiente paso redirige a `/`. |
| Abandono tras F1 | El estado es válido (defaults de PB-07 o lo que ya se guardó). El siguiente login retoma. |
| Reinicio a mitad | Hay que volver a iniciar sesión, y se retoma en `/setup/mode`. Lo que estaba en tránsito se pierde sin error. |

### 2.5 Seguridad

- **CSRF.** Todos los POST, incluidos `/setup/upstreams/test` y `/setup/finish`, pasan por `http.CrossOriginProtection`. Los GET (también `/setup/skip`) no cambian estado ni generan tráfico DNS.
- **TOTP.** F1 no cambia. Ninguna página `/setup/*` lee ni muestra el secreto.
- **Origen.** Solo IP privada, de loopback o link-local, tanto en `/setup` como en cada `/setup/*`.
- **No reabrir.** `SetupPending` solo pasa a `true` al crear un admin, y eso solo ocurre cuando no hay ninguno.
- **Presets.** El formulario envía el ID (`provider=quad9|google|cloudflare|adguard|custom`). Las direcciones salen siempre de `store.UpstreamPresets()`, y `custom_upstreams` solo se lee con `custom`. Así ningún preset produce una mezcla (AC2).
- **Query.** `speed`, `setup` y `return` se parsean de forma estricta, con valores conocidos y nada más. Los textos que se muestran los fija el servidor, nunca vienen de la query.

### 2.6 Presets y defaults (una sola función en `store`)

| ID | Nombre | Direcciones | Política (línea del template) |
|---|---|---|---|
| `quad9` | Quad9 | `9.9.9.9`, `149.112.112.112` | Bloquea sitios maliciosos (default) |
| `google` | Google | `8.8.8.8`, `8.8.4.4` | Sin filtro |
| `cloudflare` | Cloudflare | `1.1.1.1`, `1.0.0.1` | Sin filtro |
| `adguard` | AdGuard | `94.140.14.14`, `94.140.15.15` | Bloquea anuncios, rastreadores y sitios maliciosos |

```go
const DefaultDomain = "home.arpa" // exportada (hoy defaultDomain)

type UpstreamPreset struct {
	ID, Name  string   // "quad9", "Quad9"
	Upstreams []string // normalizadas "IP:53"
}

// UpstreamPresets returns the providers offered by setup, default first.
func UpstreamPresets() []UpstreamPreset

// DefaultUpstreams is the default preset's list, used for new installs.
func DefaultUpstreams() []string { return UpstreamPresets()[0].Upstreams }
```

- `Open` usa `DefaultUpstreams()` (PB-07 AC1). AC4 se cumple solo: el default solo se aplica cuando la lista está vacía.
- La etiqueta `Nombre: IP, IP` se construye en el template con un helper `hosts(preset)`, que quita el `:53`. `(default)` y la línea de política son copy del PO y se eligen por `ID`.
- `presetFor(upstreams) (store.UpstreamPreset, bool)`, un `slices.Equal`, preselecciona el radio y da nombre al proveedor en Review: el del preset, o `Custom` si no coincide ninguno.
- La ayuda de Settings (PB-07 AC2) usa los mismos nombres y frases.

### 2.7 Validación y avisos compartidos con Settings

En `web.go`, extraído de `settingsPost`:

```go
func parseDNS(domainRaw, upstreamsRaw string) (string, []string, error) // Settings y asistente
func (web *Web) saveDNS(domain string, upstreams []string) error        // un solo Update
func domainWarning(domain string) string                               // "" o texto del PO; nunca bloquea
```

- **`domainWarning`.** Devuelve el texto del PO sin el prefijo; el template añade `Heads up:`. Reglas, en orden:
  1. `local` o `*.local`: aviso de `.local`.
  2. `home.arpa` y sus subdominios: sin aviso.
  3. Si `publicsuffix.PublicSuffix` devuelve `icann == true`: aviso de dominio público, con el dominio escrito.
  4. `lan`, `home`, `internal` y `corp` dan `icann == false` y no generan aviso.
- **Dependencia.** `golang.org/x/net` pasa de indirecta a directa. No entra ningún módulo nuevo.
- **Quién usa qué.** `settingsPost`, `setupExpress` y `setupReviewPost` usan `parseDNS` y `saveDNS`.
- **Textos.** El único texto propio del asistente es el de Custom vacío: `Enter at least one server address, or pick one of the providers above.`. Si hay que reformular otros mensajes, se hace en `store`, así Settings también los recibe (paridad AC4).
- **Dónde aparece el aviso.**
  - En Review, bajo el dominio.
  - En Settings al guardar: `renderSettings` pasa `"Warning": domainWarning(state.Domain)` cuando `saved == "settings"`.
  - `layout.html` gana `{{with .Warning}}<p class="alert warn" role="status">Heads up: {{.}}</p>{{end}}`.

### 2.8 First device

- **IP para el router** (O10). `routerAddr(req) (netip.Addr, bool)` toma `req.Host`, le quita el puerto con `net.SplitHostPort` y aplica `netip.ParseAddr` y `Unmap()`.
  - Solo devuelve `ok` si es una IPv4 privada.
  - En cualquier otro caso (nombre, `localhost`, loopback, IPv6, IP pública) se muestra el texto genérico del PO.
- **Alerta.** Con `saved=express|custom` aparece `Settings saved: devices are named NAME.<domain> and other lookups go to <proveedor>.`, con los valores guardados reales. Sin `saved` no hay alerta.
- **Formularios** en orden DOM, los dos a `POST /setup/finish` con `result=complete`:
  1. El primario, "Add my first device", o "Go to devices" si ya hay dispositivos.
  2. "Skip for now", en su propio formulario. Se omite si ya hay dispositivos.
- **Pie.** "Skip setup" (2.1) también aparece aquí.
- **Destino.** Devices ya abre el alta cuando no hay dispositivos.

### 2.9 Test speed (O9)

**Qué se mide.**

- No se usa ping. ICMP necesita `CAP_NET_RAW`, que la unidad endurecida no tiene, y además mide la red, no el resolver.
- Se hacen consultas DNS reales por UDP con `miekg/dns`, que ya es dependencia, desde la Pi.
- Cada dirección recibe 5 consultas `A` en paralelo:
  - 2 nombres populares (`www.wikipedia.org`, `www.google.com`), que miden la caché del proveedor.
  - 3 nombres inventados (`<16 hex con crypto/rand>.com`), que miden la resolución en frío, como en T1.
- NXDOMAIN cuenta como respuesta. Timeout, SERVFAIL, REFUSED y errores de red cuentan como fallo.

**Qué se muestra.** Una sola cifra por proveedor:

- Es la mediana en ms enteros de todas sus respuestas (2 direcciones × 5 consultas). El peso es 3:2 a favor de los nombres en frío.
- `Fastest` marca la menor mediana. Si hay empate al milisegundo, lo llevan ambos.
- `No response` aparece cuando no contestó ninguna consulta. Con respuestas parciales se muestra la mediana de las que llegaron.
- Si nadie contestó, se muestra la `.alert.error` del PO.

**Código.** `internal/resolver/measure.go`:

```go
// Measure sends a few cached and fresh lookups to every address (IP:port), all in parallel,
// and returns each address's answer times once all answer or ctx ends. Failed lookups are left out.
func Measure(ctx context.Context, addrs []string) map[string][]time.Duration
```

- Usa un `dns.Client{Net: "udp", Timeout: measureQueryTimeout}` propio.
- Los nombres populares salen de una función.
- En `web`, `providerMedian(samples ...[]time.Duration) (time.Duration, bool)` junta las direcciones de cada proveedor.

**Límites:**

| Límite | Valor |
|---|---|
| Plazo total | 2.5 s (`context.WithTimeout`) |
| Timeout por consulta | 2 s |
| Direcciones por medición | 4 presets × 2, más Custom (solo si está marcado y es válido) hasta 4 = 12 |
| Consultas por medición | 60 como máximo |
| Frecuencia | Una medición real cada 15 s como máximo, global. Si hay una en curso, no se lanza otra. |
| Quién | Solo con sesión, asistente pendiente e IP privada |

**Rate limit.** Vive en `Web` como campo `speed speedTest`, no como variable de paquete:

```go
type speedTest struct {
	mu   sync.Mutex
	at   time.Time
	last string // último resultado codificado para la query
}
```

`run(ctx, now, addrs)` funciona así:

- Si hay una medición en curso (`TryLock` falla) o la última tiene menos de 15 s, devuelve `last` con `limited=true`.
- Si no, mide, codifica, guarda y devuelve el resultado.

`now` entra como parámetro para que los tests controlen el tiempo. `Web.measure` es una función, `resolver.Measure` por defecto, y los tests la sustituyen.

**Flujo sin JS: PRG con resultados en la query.**

- "Test speed" es el **último** submit del formulario del paso, con `formaction="/setup/upstreams/test"`.
  - Así la medición recibe el radio marcado y lo escrito en Custom.
  - No es destructivo, y Enter sigue enviando Next.
- El POST:
  1. Si Custom no está marcado o no es válido, no lo mide y muestra `—`, sin error.
  2. Llama a `speed.run`.
  3. Responde 303 a `/setup/upstreams?domain=…&provider=…&upstreams=…&return=…&speed=…[&limited=1]`.
- **Formato de `speed`:** `quad9.43,google.31,cloudflare.99,adguard.x,custom.40`. Se aceptan solo IDs conocidos, con un entero entre 0 y 9999 o `x`; el resto se ignora.
- **Al pintar** se calculan `Fastest` y la alerta de "nadie contestó". Con `limited=1` se añade `Showing the last test; try again in a few seconds.`
- **Por qué la query.** Recargar muestra lo mismo sin volver a medir, no hay que guardar nada por usuario, y los resultados desaparecen al salir del paso porque Next, Back y Edit no los arrastran. La memoria de `speedTest` solo sirve para el rate limit.
- **Settings: no en este corte.** Settings no tiene selector de proveedor, y PB-05 dará la latencia real. `Measure` y `speedTest` se pueden reutilizar tal cual.

### 2.10 Mensajes al terminar (Devices)

`devicesGet` lee `?setup=` y pasa `Msg` a `renderDevices` con un nuevo parámetro `msg string` (los demás llamadores pasan `""`). Los textos se fijan con un `switch` en el servidor y son el copy del PO:

| `setup=` | Mensaje |
|---|---|
| `complete` | `Setup complete. Add devices here whenever you're ready.` |
| `skipped` | `Setup skipped. Change the domain or DNS provider anytime in Settings.` |
| otro | nada |

### 2.11 Paso 1 (Account): copy y foco

- `checkNewPassword`, compartido con Settings, adopta el copy del PO. El máximo sigue siendo `maxPasswordLen`.
- El error de código usa el texto del PO.
- `renderSetup` recibe `focus string` (`"password"` o `"code"`) para `autofocus` y `aria-invalid`, junto con `For your security, enter the password again.`. Las contraseñas nunca se devuelven.
- Si todo va bien, redirige a `/setup/mode?created=1`.

### 2.12 Formularios y la regla de Enter

| Página | Orden DOM | Nota |
|---|---|---|
| `/setup` | un submit | Sin cambios. Sin "Skip setup": sin admin no hay producto. |
| `/setup/mode` | form "Use Express" (único submit) | "Choose settings", "Keep my saved settings…" y "Skip setup" son enlaces. |
| `/setup/domain` | 1º "Next", 2º "Use recommended (home.arpa)" (`name="use" value="recommended"`) | Oculto `return` si viene de Review. "Back" y "Skip setup" son enlaces. |
| `/setup/upstreams` | 1º "Next", 2º "Use recommended (Quad9)", 3º "Test speed" (`formaction`) | `fieldset` con 5 radios `.option` y oculto `return`. "Back" y "Skip setup" son enlaces. |
| `/setup/review` | un submit, "Save settings" | "Edit" (con `return=review`), "Back" y "Skip setup" son enlaces GET. |
| `/setup/device` | 1º "Add my first device" o "Go to devices", 2º "Skip for now" (su propio form) | "Skip setup" es un enlace al pie. |
| `/setup/skip` | un submit, "Skip setup" (`POST /setup/finish`, `result=skipped`) | "Back to setup" es un enlace a `/setup/mode`. |

"Skip setup" nunca es un submit ni un `formaction` dentro del formulario del paso. Es un enlace GET a la confirmación, así que Enter nunca lo activa.

### 2.13 Templates, progreso y estáticos

- **Templates nuevos:** `setup-mode.html`, `setup-domain.html`, `setup-upstreams.html`, `setup-review.html`, `setup-device.html` y `setup-skip.html`.
  - Usan `top`/`bottom` sin `Nav`, con `.card.narrow`; DNS provider usa la variante `.card.narrow.wide` (480 px).
  - El `Title` es `Setup · <paso>`.
  - Un `{{define "setup-skip-link"}}` en `layout.html` pinta el enlace del pie, para no repetirlo en cada template.
- **Progreso:** `{{define "setup-steps"}}` en `layout.html`.
  - Es una `ol.progress` con `aria-label="Setup progress"`, `aria-current="step"` y `(done)` en `.sr`.
  - Debajo va el texto `Step N of 4: …` y, en Custom, el subpaso.
  - Lo alimenta `setupSteps(phase int, sub string, express bool) []stepRow`, donde `stepRow` es `{Name, Note string; Done, Current bool}`.
  - En Express, la fase 3 aparece hecha con `Note: "Default"`.
- **CSS:** `.alert.warn` (AA en los dos temas, compartida con PB-10), `.progress`, `.option` y `.wide`. También se usan `code`, `.pill.on` y `.pill.off`.
- **`app.js` (opcional):**
  - Escribir o enfocar el campo Custom marca su radio.
  - Test speed cambia a `Testing…` y queda deshabilitado mientras se envía.
  - JS nunca oculta el campo.

### 2.14 Archivos que se tocan

| Archivo | Cambio |
|---|---|
| `internal/store/store.go` | `DefaultDomain`, `UpstreamPreset`, `UpstreamPresets` (4), `DefaultUpstreams` y `State.SetupPending`. `Open` usa los defaults. |
| `internal/resolver/measure.go` (nuevo) | `Measure` y los nombres de prueba. |
| `internal/web/setup.go` (nuevo) | Recibe el paso 1 movido desde `web.go`. Añade `wizard`, `localClient`, los handlers de 2.1 (incluidos `setupSkipGet` y `setupFinish`), `presetFor`, `providerMedian`, `speedTest`, el parseo y la codificación de `speed`, `routerAddr`, `setupSteps` y `returnTarget(return string)`. |
| `internal/web/web.go` | Rutas, `parseDNS`, `saveDNS`, `domainWarning`, `Warning` en Settings, redirección en `loginPost`, `?setup=` en `devicesGet`/`renderDevices` (`msg`), y los campos `speed`/`measure` en `Web`. |
| `internal/web/templates/` | 6 templates nuevos. `layout.html` gana `Warning`, `setup-steps` y `setup-skip-link`. Copy de `setup.html` y de la ayuda de `settings.html`. |
| `internal/web/static/style.css`, `app.js` | `.alert.warn`, `.progress`, `.option`, `.wide` y las mejoras JS opcionales. |
| `go.mod` | `golang.org/x/net` pasa a dependencia directa. |
| `README.md`, `CLAUDE.md` | Asistente, `SetupPending`, Skip y Test speed (qué mide y sus límites). |

**Lint:**

- Los handlers tienen una sola responsabilidad, para cumplir funlen y cyclop. `Measure` se parte en `queryOnce` y `freshName`.
- Errores envueltos con `%w`.
- Ninguna variable de paquete nueva: presets y nombres son funciones, y los límites son constantes.

## 3. Orden de implementación

Cada paso compila, pasa los tests y deja el lint en 0.

1. **PB-07, defaults:** `DefaultDomain`, `UpstreamPresets` (4) y `DefaultUpstreams`. `Open` los usa. Ayuda de Settings. Tests de `store`.
2. **Validación y avisos compartidos:** `parseDNS`, `saveDNS`, `domainWarning`, `Warning` en el layout y `.alert.warn`. Settings avisa al guardar.
3. **Mover setup** a `setup.go` sin cambios.
4. **Copy y foco de F1.** El 409 se pinta sobre `login.html`. Se actualizan los tests que comparan mensajes.
5. **`SetupPending`, Skip y mensajes:** el campo, `loginPost` (`resumed`), `wizard`, `/setup/mode` (`created`/`resumed`, "Keep my saved settings…"), `GET /setup/skip`, `POST /setup/finish` (`result`), `setup-skip-link` y `?setup=` en Devices. A partir de aquí el asistente ya se puede saltar.
6. **Express y First device:** `POST /setup/express`, `GET /setup/device` (con "Go to devices") y `routerAddr`. El camino Express queda completo.
7. **Custom Domain:** GET/POST, "Use recommended" y `return=review`.
8. **Custom DNS provider sin medición:** presets por ID, etiquetas `Nombre: IPs`, `presetFor`, error de Custom vacío y `return=review`.
9. **`resolver.Measure`** y sus tests. Se puede hacer en paralelo con los pasos 5 a 8.
10. **Test speed:** `POST /setup/upstreams/test`, `speedTest`, `speed`, `Fastest`, `No response` y `limited`.
11. **Custom Review:** GET/POST, enlaces "Edit" con `return=review`, aviso en línea, Save, errores en Review y redirecciones a los pasos que faltan.
12. **Progreso y pulido:** `setup-steps`, CSS, JS opcional, README y CLAUDE.md.

Los pasos 1 a 4 y el 9 no dependen de las pantallas nuevas y se pueden mergear antes.

## 4. Plan de tests

Todos son white-box, en `*_internal_test.go`, con testify: tablas con `test` como variable, nombres snake_case, `t.Parallel()`, `require.EqualError` cuando hay varios caminos de error, y helpers al final con `t.Helper()`.

Helpers:

- `setupAdmin` termina el asistente (`POST /setup/finish`), así que los tests de Devices no cambian.
- `createAdmin` deja el flujo en `/setup/mode`.
- `startWeb` sustituye `web.measure` por un fake determinista que cuenta sus llamadas.

**`internal/store`**
- `TestOpenDefaults`: sin fichero, carga `DefaultDomain` y Quad9. Con upstreams propios en el fichero, los conserva (PB-07 AC4).
- `TestUpstreamPresets`: el orden es quad9, google, cloudflare, adguard. Cada preset tiene 2 direcciones, `NormalizeUpstreams` no las cambia y los IDs son únicos.
- `TestSetupPendingJSON`: un admin sin el campo da `false`, `true` sobrevive al ida y vuelta, y `false` no se serializa.

**`internal/resolver/measure_internal_test.go`** (servidores `dns.Server` en `127.0.0.1:0`, con `t.Context()`)
- `TestMeasure` (tabla):
  - `answers`: 5 muestras mayores que 0.
  - `nxdomain_counts_as_answer`.
  - `servfail_is_left_out`.
  - `silent_server`: 0 muestras, y vuelve antes del plazo más un margen.
  - `parallel`: con un servidor con retardo de 300 ms, el total ronda los 300 ms.
- `TestFreshNames`: los nombres son distintos y terminan en `.com`.

**`internal/web/settings_internal_test.go`**
- Los tests existentes siguen pasando. Solo cambian los textos de contraseña (paso 4).
- `TestWebSettingsDomainWarning` (tabla):
  - `local` y `example_com` se guardan, y `?saved=settings` muestra `Heads up:`.
  - `home_arpa` y `lan` no lo muestran.
  - Sin `saved` no se muestra.

**`internal/web/setup_internal_test.go`**

Unitarios:
- `TestDomainWarning` (tabla): `home_arpa`, `sub_home_arpa`, `lan`, `home`, `internal` y `corp` dan `""`. `local`, `printer_local`, `example_com` y `dev` dan texto.
- `TestRouterAddr` (tabla): `private_ipv4` y `private_ipv4_with_port` se muestran. `hostname`, `localhost`, `loopback`, `ipv6` y `public_ipv4` dan el texto genérico.
- `TestProviderMedian` (tabla): `odd`, `even`, `two_addresses_merged`, `no_samples`.
- `TestParseSpeed` (tabla): `valid`, `no_response`, `unknown_id_ignored`, `out_of_range_ignored`, `garbage_ignored`, `fastest_tie`, `all_no_response`.
- `TestSetupMessage` (tabla, para el `switch` de Devices): `complete`, `skipped`, `unknown_is_empty`.

Flujo:
- `TestWebSetupStartsWizard`: crear el admin lleva a `/setup/mode` con "Admin account created" y deja `SetupPending`.
- `TestWebSetupExpress`: Express y luego finish, con 3 POST en total. El estado final es igual al de `store.Open` más el admin (AC3), `SetupPending` es `false`, y se aterriza en `/?setup=complete` con `Setup complete.` y el alta abierta.
- `TestWebSetupCustom` (tabla con los 4 presets y custom): guarda exactamente lo elegido, no guarda nada antes de Save, y con un preset ignora `custom_upstreams`.
- `TestWebSetupCustomRejects` (tabla): dominio inválido, Custom vacío, IP inválida y provider desconocido dan 400, conservan lo escrito y no cambian el estado.
- `TestWebSetupReviewRejectsTampered`: Review con 400, el error y "Edit".
- `TestWebSetupUseRecommended`: ignora lo escrito en Domain y en DNS provider.
- `TestWebSetupReviewFlow` (tabla):
  - `edit_domain_returns_to_review`: "Edit" lleva `return=review`, y el POST válido de Domain vuelve a `/setup/review` con el dominio nuevo y los upstreams intactos.
  - `edit_provider_returns_to_review`: igual con DNS provider.
  - `no_return_advances`: sin `return`, Domain va a DNS provider.
  - `bad_return_ignored`: `return=evil` avanza normal.
  - `review_without_values`: redirige a `/setup/domain`.
  - `local_warning`: Review muestra el aviso.
- `TestWebSetupSkip`:
  - El enlace "Skip setup" aparece en mode, domain, upstreams, review y device, y no en `/setup`.
  - `GET /setup/skip` muestra los valores vigentes.
  - `POST /setup/finish` con `result=skipped` deja `SetupPending=false` y aterriza en `/?setup=skipped` con `Setup skipped.`
  - El dominio y los upstreams no cambian.
- `TestWebSetupDevice` (tabla):
  - `no_devices`: "Add my first device" y "Skip for now", los dos con `result=complete`.
  - `with_devices`: solo "Go to devices".
  - `host_is_name`: texto genérico.
- `TestWebSetupResume`:
  - Tras crear el admin, logout y login llevan a `/setup/mode?resumed=1` con "Welcome back".
  - "Keep my saved settings…" solo aparece con valores que no son los defaults.
  - Tras finish o skip, el login va a `/`.
  - Un estado antiguo va a `/`.
- `TestWebWizardGuards` (tabla):
  - Sin sesión: `/login`.
  - IP no privada: 403.
  - Asistente terminado: 303 a `/` en cada ruta `/setup/*`, incluida `/setup/skip`.
  - `GET /setup` con admin: 404.
- `TestWebSetupFirstAdminWins`: el segundo `POST /setup` responde 409 con la página de login y el texto del PO.
- `TestWebSetupRejects` (actualizado): mensajes nuevos, `autofocus` en el campo correcto, y la contraseña no aparece en el HTML.
- `TestWebWizardCrossOrigin`: un POST cross-site a `/setup/express`, `/setup/upstreams/test` y `/setup/finish` es rechazado.
- `TestWebSetupSecretNotLeaked`: ninguna página `/setup/*` contiene el `TOTPSecret`.

Test speed:
- `TestWebSetupUpstreamLabels`: aparecen `Quad9: 9.9.9.9, 149.112.112.112 (default)`, las IPs de Google, Cloudflare y AdGuard, y `Custom`. Quad9 viene marcado por defecto.
- `TestWebSetupSpeedTest` (tabla):
  - `presets_only`: 8 direcciones al fake, y 303 con `speed`.
  - `custom_marked_valid`: se mide también Custom.
  - `custom_invalid`: Custom muestra `—`, sin error.
  - `custom_over_cap`: solo se miden 4 direcciones Custom.
  - `reload_does_not_remeasure`.
  - `selection_unchanged`.
  - `keeps_return`: `return=review` sobrevive a Test speed.
- `TestWebSetupSpeedTestRateLimit`: dos POST hacen una sola llamada al fake (el segundo con `limited=1` y el mismo `speed`). Con `now` + 15 s se vuelve a medir.
- `TestWebSetupSpeedTestGuards`: sin sesión, con el asistente terminado o desde una IP no privada, el fake no se llama.

**Manual:**
- Los dos modos y Skip setup con JS desactivado.
- Enter en cada paso.
- 360 px en los dos temas.
- Test speed en la Pi: menos de 3 s, con cifras del orden de las de T1.
- `golangci-lint run ./...` sin issues.

## 5. Riesgos

- Si crecen los pasos, el PRG con la query aguanta 4 o 5 campos. Por encima, habría que guardar borradores en `State`.
- `publicsuffix` va compilado con `x/net`, así que un TLD nuevo no da aviso hasta actualizar la dependencia. Es aceptable porque el aviso no bloquea.
- Test speed es una muestra pequeña (10 consultas por proveedor). El copy del PO ya lo dice, y la latencia sostenida la cubre PB-05.
- Si un proveedor sintetiza NXDOMAIN desde caché (RFC 8198), los nombres inventados salen optimistas. Afecta a todos por igual.
- Con AdGuard algunas webs o apps pueden fallar. Su línea lo dice, y no es el default.

## 6. Diferencias con el plan de diseño

Ninguna.
