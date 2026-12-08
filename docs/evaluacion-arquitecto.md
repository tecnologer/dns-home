# Evaluación de arquitectura: velocidad y resiliencia del reenvío DNS

**2026-12-07 · Evalúa `docs/investigacion-velocidad-dns.md` contra el código en `main` (fc3cf9b).**
Escala de diseño: 10 a 40 dispositivos, decenas de consultas por segundo como mucho, una Pi, un operador.

---

## 1. Veredicto

El documento acierta en el diagnóstico y en el orden (corregir el reenvío antes de cachear), pero propone un sistema del tamaño de un resolver de ISP: cuatro límites de concurrencia, doble límite de caché, histogramas de 16 rangos por upstream, orden adaptativo con media móvil, pausa por caída, prefetch, TTL locales diferenciados. Para esta escala, la mitad sobra. Lo que queda cabe en unas 400 líneas nuevas dentro de `internal/resolver`, sin dependencias nuevas, sin flags nuevos y sin campos nuevos en `State`.

**Drivers que mandan:**

| Driver | Consecuencia |
|---|---|
| D1. La caché no debe poder envenenarse | Reenvío corregido (ID, pregunta, EDNS) antes de cualquier caché |
| D2. Una pérdida UDP hoy cuesta 2 s | Hedge simple en lugar de serie con 2 s por intento |
| D3. Los nombres populares no ganan nada hoy | Caché en memoria con coalescencia |
| D4. Los nombres locales no pueden depender de internet | Lo local se resuelve antes que caché y upstream, como hoy |
| D5. Un binario, sin CGO, lint a 0, sin escribir en la SD | Biblioteca estándar, todo en memoria, valores como constantes |

---

## 2. Evaluación punto por punto

### 2.1 Correcto y necesario

| Propuesta | Verificación en el código | Comentario |
|---|---|---|
| ID nuevo hacia el upstream | `forward` pasa `req` tal cual a `ExchangeContext`, así que el ID del cliente sale a internet | Correcto. Un IoT con IDs secuenciales deja al atacante solo el puerto por adivinar. miekg/dns v1 abre un socket nuevo por `Exchange`, así que el puerto de origen ya es aleatorio: eso no hay que tocarlo |
| Validar la pregunta | miekg/dns descarta IDs que no coinciden, pero no mira `Question` | Correcto y barato: comparar nombre (sin mayúsculas), tipo y clase, más `Response` y `Opcode` |
| EDNS 1232 y OPT propio | Hoy el OPT del cliente (tamaño, cookies, ECS, padding) llega al upstream | Correcto. Además, la respuesta del upstream vuelve con su OPT al cliente: hay que quitarlo y poner uno propio |
| Misma política en los dos upstreams | El default de `store.Open` es `1.1.1.1:53, 8.8.8.8:53`; el estado del operador tiene `8.8.8.8, 9.9.9.9` | Correcto, pero es configuración, no código: ver 3.6 |
| Hedge | Hoy serie con 2 s UDP + 3 s TCP, plazo 5 s | Correcto, con menos piezas: ver 3.2 |
| Caché con coalescencia | No existe | Es la única ganancia de mediana. Biblioteca estándar, de acuerdo |
| No cachear nombres locales | `answerLocal` corre antes | Ya garantizado por el orden de `respond`; mantenerlo |
| SOA en negativos locales | `answerLocal` devuelve NXDOMAIN y NOERROR vacíos sin autoridad | Correcto y barato. También aplica a dispositivos MAC ausentes y a AAAA de un dispositivo IPv4 |
| Medir | No hay contadores | Correcto, pero con muchos menos números: ver 3.5 |
| No DoT/DoH/DoQ, no Unbound en el producto | | De acuerdo |

### 2.2 Sobredimensionado: simplificar

| Propuesta del documento | Propuesta aquí | Por qué |
|---|---|---|
| 600 ms por intento + 1 s total + reintento TCP compartido | Un solo plazo de **1,5 s** para toda la resolución; ningún intento tiene plazo propio | Con hedge, cortar un intento a los 600 ms solo tira una respuesta lenta pero válida (nombres fríos que el upstream resuelve recursivamente). El hedge ya cubre la pérdida |
| Orden por media móvil con margen del 20 % / 10 ms | Orden de la lista del operador | Dos direcciones del mismo proveedor tienen latencias parecidas. Si no, el operador reordena en Settings |
| Umbral adaptativo 3x media (50 a 300 ms) | Constante `hedgeDelay = 100 ms` | Se revisa con el contador de hedges, no con código |
| Pausa de 5 a 30 s con sonda tras fallos seguidos | Nada | Un primario caído cuesta 100 ms por fallo de caché, y la caché hace raros esos fallos |
| Reglas por rcode (REFUSED, FORMERR, SERVFAIL pendiente) | Gana el primer NOERROR o NXDOMAIN. Cualquier otro rcode o error lanza el siguiente intento sin esperar. Si ninguno gana, se devuelve la primera respuesta recibida (con su rcode) o SERVFAIL | Cubre REFUSED-de-ambos sin casos especiales |
| 2 048 entradas **y** 4 MiB con cuenta de bytes; 512 negativos máximo | `maxEntries = 4096` y no se guardan respuestas de más de `maxEntryBytes = 4096` bytes empaquetadas. Peor caso: 16 MiB | Una cota por entrada da el mismo límite de memoria sin contabilidad. La cuota de negativos sobra |
| Expulsión: vencidas primero, después LRU | Al llenarse: borrar las vencidas fuera de la ventana de vencidos; si sigue llena, borrar una entrada arbitraria (iteración de map) | CoreDNS hace expulsión aleatoria. Con 4 096 entradas para una casa casi nunca se llega. Sin `container/list`. Marcar con `ponytail:` el techo y la mejora (LRU) |
| NXDOMAIN vale para todos los tipos del nombre (RFC 8020), CNAME que termina en NXDOMAIN | Todo negativo se guarda solo para su clave exacta (nombre, tipo, clase, DO, CD) | Correcto por construcción, solo pierde algún acierto |
| Fallo final cacheado 2 s con espera creciente | No cachear fallos | La coalescencia ya junta las ráfagas; los stubs reintentan con su propio backoff. Agregar 2 s planos si las métricas muestran tormentas de reintentos |
| Camino sin caché para consultas con opciones desconocidas | Nada | Las opciones del cliente se descartan siempre (OPT propio), así que no influyen en la respuesta |
| Cuatro límites de concurrencia (32/64/32/256) | Un semáforo: `maxInflight = 64` resoluciones hacia upstream. Lleno: SERVFAIL sin cachear | Locales y aciertos de caché nunca pasan por él. Un solo número protege la Pi de un dispositivo que dispara nombres aleatorios |
| Serve-stale con reintento cada 30 s por nombre, EDE | Solo cuando la resolución fresca falla: positivo, vencido hace menos de 6 h, TTL 30 s. Sin limitador de reintentos ni EDE | En casa, si internet cayó, una IP vieja de un servidor externo vale poco. Se deja porque cuesta unas 15 líneas una vez hecha la caché, y ayuda en caídas del proveedor DNS con internet arriba |
| Contadores: 8 resultados + 9 por upstream + histograma de 16 rangos + cache + concurrencia máxima | Ver 3.5: 8 contadores globales + 4 por upstream | Los percentiles se miden desde fuera con dnspyre, que es lo que la metodología ya pide. Dentro del proceso basta saber proporciones |

### 2.3 Descartar (YAGNI a esta escala)

- **Prefetch:** sin datos de que ayude en una casa; añade una goroutine y una política. Revisar solo si `CacheMisses` por vencimiento domina.
- **TTL local diferenciado (300 s):** ahorra consultas LAN de 1 ms y retrasa ver cambios de la UI en los clientes. Queda en 60 s.
- **Estado atómico en lugar de `Snapshot()`:** copiar 40 dispositivos cuesta microsegundos. Solo con un perfil que lo muestre.
- **Expvar / Prometheus / logs por consulta:** expvar expone en un puerto, y la UI ya tiene sesión.
- **Unbound como control:** útil como experimento de medición del operador, no afecta la arquitectura.

### 2.4 Lo que falta en el documento

1. **Invalidar la caché al cambiar los upstreams.** Si el operador pasa de Google a Quad9, la caché seguiría sirviendo respuestas sin filtrar hasta 1 h. Solución sin acoplar `web` y `resolver`: la caché guarda la lista de upstreams con la que se llenó (`strings.Join`) y se vacía cuando la del `Snapshot()` difiere.
2. **PTR de direcciones privadas desconocidas.** `answerPTR` devuelve `nil` y la consulta `x.168.192.in-addr.arpa` sale hacia Google: filtra la topología de la LAN y tarda unos 30 ms para recibir un NXDOMAIN. RFC 6303: responder NXDOMAIN local (con SOA) para `10/8`, `172.16/12`, `192.168/16`, `169.254/16` y `127/8` cuando no hay dispositivo con esa dirección. Se resuelve en `answerPTR` con `netip.Addr.IsPrivate()`, `IsLoopback()` e `IsLinkLocalUnicast()`.
3. **El OPT de la respuesta al cliente.** El documento habla del OPT hacia el upstream; también hay que quitar el del upstream al responder y poner uno propio solo si el cliente mandó EDNS (con DO copiado y tamaño 1232). `ServeDNS` ya trunca según el tamaño del cliente; eso se mantiene.
4. **El orden de `main.go`.** Hoy `web.New` se construye antes que `resolver.New`. Para mostrar métricas hay que invertirlo.
5. **El default de upstreams** (`1.1.1.1` + `8.8.8.8`) mezcla proveedores, aunque con la misma política (sin filtrado). Para nuevas instalaciones conviene `8.8.8.8:53, 8.8.4.4:53`, coherente con la medición.
6. **Respuesta SOA en el apex.** Con un SOA local definido, una consulta `SOA` al apex debería devolverlo en Answer; hoy devuelve vacío.

### 2.5 Riesgos

| Riesgo | Mitigación |
|---|---|
| Hedge al 100 % del tráfico si el primario suele tardar más de 100 ms (nombres fríos) | Contador `Hedged / Forwarded` en la UI. Si pasa del 10 %, subir `hedgeDelay` |
| Mezcla de políticas con hedge (una respuesta filtrada o no según quién gana) | Texto de ayuda en Settings; no se puede detectar en código |
| Caché con TTL mal descontado (respuestas eternas) | Tests con reloj inyectado; TTL 0 nunca se guarda; `maxTTL` 1 h |
| Goroutines del hedge que sobreviven | Todas usan el mismo contexto de la resolución, cancelado al ganar; canal de resultados con buffer `len(upstreams)` para que nadie se bloquee al escribir |
| funlen y cyclop en la carrera de intentos | Separar en lanzar intento, recoger resultados y decidir ganador (ver 3.2) |

---

## 3. Arquitectura propuesta

### 3.1 Flujo

```
ServeDNS(writer, req)
  └─ respond(ctx, req, client)
       ├─ len(Question) != 1 ───────────────────────────► FORMERR
       ├─ answerLocal(...)  (+ SOA en negativos, PTR privados) ─► respuesta local
       └─ resolve(ctx, req, state.Upstreams)
            ├─ cache.lookup(key)   fresca ─────────────► fromCache(req, entry)
            ├─ cache.join(key)     ya en curso ────────► espera y fromCache
            └─ líder: semáforo ─► race(ctx, query, upstreams)
                                    └─ exchange(ctx, query, upstream) x N, escalonados 100 ms
                                 ─► cache.store(key, resp) y despierta a los que esperan
                                 ─► falló: entrada vencida < 6 h ? stale (TTL 30) : SERVFAIL
  └─ Truncate(tamaño UDP del cliente), WriteMsg
```

Todo vive en `internal/resolver`. Ningún otro paquete conoce la caché ni el hedge. `web` solo lee una foto de contadores.

### 3.2 Archivos

| Archivo | Estado | Responsabilidad | No debe |
|---|---|---|---|
| `internal/resolver/resolver.go` | Modificado | `Server`, `New`, `ServeDNS`, `respond`, `answerLocal`, `answerPTR`, `reply`, `soa`. `forward` desaparece, reemplazado por `resolve` | Hablar con upstreams directamente |
| `internal/resolver/upstream.go` | Nuevo | `exchange` (un intento) y `race` (hedge) | Saber de la caché o de clientes |
| `internal/resolver/cache.go` | Nuevo | Tipo `cache`: entradas, coalescencia, TTL, vencidos, vaciado por cambio de upstreams | Hacer I/O de red |
| `internal/resolver/stats.go` | Nuevo | `Stats`, `UpstreamStats`, contadores atómicos, `Server.Stats()` | Formatear para HTML |
| `internal/web/web.go` | Modificado | `New` recibe `dnsStats func() resolver.Stats`; `renderSettings` lo pasa al template | Importar nada más del resolver |
| `internal/web/templates/settings.html` | Modificado | Bloque "DNS" con los contadores y ayuda sobre la política de upstreams | Usar JS: es una tabla estática, se refresca recargando |
| `cmd/dns-home/main.go` | Modificado | Construir el resolver antes que la UI y pasar `dnsResolver.Stats` | |
| `internal/store/store.go` | Modificado (1 línea) | Default de upstreams `8.8.8.8:53, 8.8.4.4:53` | Validar la política de proveedores |

### 3.3 Piezas en prosa

**`exchange(ctx, req *dns.Msg, upstream string) (*dns.Msg, error)`** en `upstream.go`. Arma una consulta propia: copia la pregunta, `RecursionDesired`, `CheckingDisabled` y el bit DO del cliente; ID de `dns.Id()`; OPT nuevo con `SetEdns0(ednsSize, do)` donde `ednsSize = 1232`; nada más del OPT del cliente. Envía por UDP con el `dns.Client` actual (sin `Timeout` propio: manda el `ctx`). Si la respuesta viene truncada, repite por TCP al mismo upstream con el mismo `ctx`. Valida con `validReply(query, resp) error`: `Response` puesto, `Opcode` igual, exactamente una pregunta igual a la enviada (nombre con `strings.EqualFold`, tipo, clase). Una respuesta inválida es un error del intento. Errores envueltos con `%w` y el upstream en el mensaje.

**`race(ctx, query, upstreams []string) (*dns.Msg, error)`** en `upstream.go`. Crea un contexto hijo cancelable. Lanza el intento 0; luego, en un bucle con `select`, espera un resultado o un `time.Timer` de `hedgeDelay`. Al vencer el timer, o al llegar un resultado que no gana, lanza el siguiente upstream si queda. Un resultado gana si su rcode es NOERROR o NXDOMAIN. Al ganar, cancela el resto y devuelve. Al agotarse todos los intentos, devuelve la primera respuesta no ganadora recibida, o un error. Para respetar funlen/cyclop: `launch(ctx, idx)` (goroutine que escribe en un canal con buffer `len(upstreams)`), `wins(resp) bool` y el bucle `race`. Cada intento actualiza los contadores de su upstream.

**`cache`** en `cache.go`:

- Campos: `sync.Mutex`; `entries map[cacheKey]*cacheEntry`; `inflight map[cacheKey]*flight`; `upstreams string` (con qué lista se llenó); `now func() time.Time` (inyectable en tests, `time.Now` en `New`).
- `cacheKey`: nombre en minúsculas, tipo, clase, `do`, `cd`.
- `cacheEntry`: `packed []byte` (el mensaje empaquetado, inmutable), `stored time.Time`, `ttl time.Duration` (mínimo de los TTL de Answer, Ns y Extra sin el OPT, o el TTL negativo del SOA), `negative bool`.
- `flight`: `done chan struct{}` y el resultado (`*cacheEntry` o nada). Los que esperan seleccionan entre `done` y su propio `ctx`.
- Operaciones: `begin(key, upstreams) (entry *cacheEntry, fresh bool, wait *flight, leader bool)` hace en una sola sección crítica lo que no puede separarse: vaciar si cambió la lista de upstreams, devolver una entrada fresca, unirse a un vuelo existente o registrarse como líder. Así no hay carrera entre "no está" y "ya está en curso". `finish(key, resp)` decide si se guarda, guarda, quita el vuelo y cierra `done`. `stale(key) (*cacheEntry, bool)` devuelve una positiva vencida hace menos de `staleWindow`.
- Qué se guarda (`ttlFor(resp) (time.Duration, bool)`): NOERROR con respuestas, TTL mínimo con tope `maxTTL = 1 h`; NXDOMAIN o NOERROR vacío con SOA en autoridad: `min(SOA.Hdr.Ttl, SOA.Minttl)` con tope `maxNegativeTTL = 5 min`. No se guarda: TTL 0, negativos sin SOA, truncadas, otros rcodes, más de `maxEntryBytes`.
- Expulsión al insertar si `len(entries) >= maxEntries`: primero las vencidas hace más de `staleWindow`; si sigue lleno, una cualquiera.

**`fromCache(req, entry, now) *dns.Msg`** en `cache.go`. Desempaqueta, pone el ID y la pregunta del cliente (conserva sus mayúsculas), resta la edad a cada TTL (mínimo 0; para vencidos, `staleTTL = 30 s` sin superar el original), quita el OPT guardado y pone uno propio si el cliente usó EDNS. La misma función arma la respuesta del líder, así los dos caminos son idénticos.

**`resolve(ctx, req, upstreams)`** en `resolver.go`. Orquesta lo anterior. El líder resuelve con un contexto propio `context.WithTimeout(context.WithoutCancel(ctx), resolveTimeout)` (1,5 s) para que no lo cancele un cliente que se va. Toma el semáforo (`chan struct{}` de capacidad `maxInflight`) sin bloquear: si está lleno, responde SERVFAIL. `ServeDNS` baja su plazo de 5 s a `resolveTimeout` más un margen pequeño.

**SOA local** en `resolver.go`. `soa(domain)` arma un `dns.SOA` del dominio local: `Ns` y `Mbox` derivados del dominio (`ns.<domain>`, `hostmaster.<domain>`), `Serial` 1, `Minttl` y TTL del registro `negativeTTL = 5`. Se agrega en `Ns` a todo NXDOMAIN y NOERROR vacío que produce `answerLocal` (incluidos MAC ausente, tipo inexistente y PTR privado desconocido). Una consulta `SOA` al apex lo devuelve en `Answer`.

**PTR privados** en `answerPTR`: si no hay dispositivo con esa dirección y la dirección es privada, loopback o link-local, NXDOMAIN con SOA en lugar de `nil`.

### 3.4 Configuración

Nada nuevo en `State` ni en flags. Todo son constantes en `internal/resolver`, porque ningún requisito pide que el operador las ajuste y cada flag es un caso de prueba más:

| Constante | Valor | Archivo |
|---|---|---|
| `ednsSize` | 1232 | `upstream.go` |
| `hedgeDelay` | 100 ms | `upstream.go` |
| `resolveTimeout` | 1,5 s | `resolver.go` |
| `maxInflight` | 64 | `resolver.go` |
| `maxEntries` / `maxEntryBytes` | 4096 / 4096 | `cache.go` |
| `maxTTL` / `maxNegativeTTL` | 1 h / 5 min | `cache.go` |
| `staleWindow` / `staleTTL` | 6 h / 30 s | `cache.go` |
| `localTTL` / `negativeTTL` | 60 / 5 (s) | `resolver.go` |

Se eliminan `forwardTimeout`, `udpTimeout` y `tcpTimeout`. La política de upstreams se queda en la lista de Settings, con una línea de ayuda en el template: "Use addresses from one provider (e.g. 8.8.8.8, 8.8.4.4 or 9.9.9.9, 149.112.112.112); the second is queried if the first is slow." Una constante pasa a flag solo cuando una medición en la Pi lo pida.

### 3.5 Métricas y UI

`Stats` es un struct de valores (no punteros) que `Server.Stats()` arma leyendo `atomic.Uint64`:

- Globales: `Local`, `CacheHits`, `Coalesced`, `Forwarded` (resoluciones de líder), `Hedged` (intentos lanzados por timer), `Stale`, `Failures` (SERVFAIL final, incluye semáforo lleno), `CacheEntries`, y `Since` (arranque).
- Por upstream (`[]UpstreamStats`, en el orden de la lista): `Addr`, `Answers`, `Errors`, `Wins`, `AvgLatency` (suma de latencias / respuestas). Se guardan en un `map[string]*upstreamCounters` bajo mutex, reiniciado junto con la caché cuando cambia la lista.

La tasa de aciertos (`CacheHits / (CacheHits + Coalesced + Forwarded)`) y el porcentaje de hedges los calcula el template o `renderSettings`, no el resolver. `web.New` recibe `dnsStats func() resolver.Stats`; si es `nil` (tests de `web` que no lo necesitan) el bloque no se muestra. Sin JS: se actualiza al recargar. Los contadores viven en memoria y se pierden al reiniciar, igual que las sesiones.

Percentiles y pruebas de carga: desde fuera, con dnspyre, como pide la metodología del documento.

### 3.6 Política de upstreams

No se valida en código (no hay forma fiable de saber qué filtra cada IP). Tres acciones: default nuevo en `store.Open`, texto de ayuda en Settings, y el operador cambia su estado actual a `8.8.8.8, 8.8.4.4` antes de activar el hedge. El vaciado de caché por cambio de lista hace que el cambio se vea al instante.

---

## 4. Tests

Convenciones del repo: `*_internal_test.go`, testify, tablas con `test`, nombres snake_case, `t.Parallel()`, `t.Context()` en toda llamada de red, helpers al final con `t.Helper()`. El helper `startDNS` existente (UDP en `127.0.0.1:0`) es la base; se agrega `startDNSBoth(t, handler) string` que levanta UDP y TCP en el mismo puerto para el caso truncado.

| Archivo de test | Casos |
|---|---|
| `upstream_internal_test.go` | `exchange`: `fresh_id` (el upstream falso registra el ID recibido; dos consultas con el mismo ID de cliente no lo reciben ambas, probabilidad de falso fallo 1/2^32); `edns_rewritten` (cliente manda OPT 4096 con cookie, el upstream ve 1232 y sin opciones, DO conservado); `question_mismatch` (el upstream contesta otro nombre: error); `truncated_retries_tcp` (UDP responde TC, TCP la completa). `race`: `primary_answers`; `slow_primary_hedged` (primario duerme 1 s, secundario contesta con otra IP: gana el secundario; se comprueba la IP, no el tiempo, para no ser frágil con `-race`); `servfail_tries_next`; `all_refused_returns_refused`; `all_down_errors` con `127.0.0.1:1`. Ninguna goroutine queda viva: el upstream lento observa la cancelación del cliente |
| `cache_internal_test.go` | Tabla de `ttlFor`: `positive_min_ttl`, `positive_capped`, `ttl_zero_not_stored`, `nxdomain_with_soa`, `negative_capped`, `negative_without_soa_not_stored`, `truncated_not_stored`, `servfail_not_stored`, `too_big_not_stored`. Con reloj falso: `ttl_decrements`, `expired_is_miss`, `stale_within_window` (TTL 30), `stale_outside_window`, `negative_aaaa_does_not_hide_a`, `upstreams_changed_flushes`, `eviction_keeps_limit` (insertar `maxEntries + 100`). `fromCache` conserva ID y mayúsculas del cliente y solo pone OPT si el cliente lo pidió |
| `resolver_internal_test.go` (ampliado) | Coalescencia: upstream que cuenta llamadas con `atomic.Int32` y bloquea en un canal; 20 clientes concurrentes con IDs distintos; se libera; cuenta 1 y cada cliente recibe su ID. `second_query_from_cache` (cuenta 1 tras dos consultas seguidas). `stale_when_upstream_down`: se llena la caché, se cambia el handler a no responder, se avanza el reloj, la respuesta lleva TTL 30. Locales: `nxdomain_has_soa`, `missing_mac_has_soa`, `apex_soa`, `private_ptr_nxdomain` (192.168.1.99), `public_ptr_forwarded` (el caso actual con 1.1.1.1 sigue pasando). `local_never_forwarded`: con upstream que falla el test si recibe algo |
| `stats_internal_test.go` | Una consulta local, un acierto, un fallo: los contadores cuadran |
| `web/settings_internal_test.go` | `stats_shown` con un `dnsStats` falso; `stats_hidden_without_source` con `nil` |

El reloj se inyecta como campo `now` del `cache` (sin variable de paquete). El ID no se inyecta: el test probabilístico de arriba basta y evita un campo más.

---

## 5. Orden de implementación

```
1. SOA local + PTR privados ──────────────────────────────┐ (independiente, pequeño)
2. stats.go mínimo (Local, Forwarded, Failures, upstream)  │ línea base antes de cambiar el reenvío
3. exchange: ID nuevo, validación, EDNS, OPT al cliente ───┤ requisito de 4 y 5
4. race (hedge) + resolveTimeout 1,5 s + default/ayuda ────┤ depende de 3; el operador cambia sus upstreams aquí
5. cache + coalescencia + semáforo + vaciado por upstreams ┤ depende de 3 (nunca cachear sin validar)
6. serve-stale ────────────────────────────────────────────┘ depende de 5
7. Bloque de métricas en Settings + reorden de main.go       puede ir con 2 y crecer en cada paso
```

1 y 2 pueden ir en paralelo. 4 y 5 son independientes entre sí, pero ambos requieren 3. Cada paso es un commit que deja `go test -race ./...` y `golangci-lint run ./...` en verde.

---

## 6. Qué cambiaría si fallan las suposiciones

- **Si la tasa de aciertos es baja** (menos del 30 % tras una semana): revisar primero si se expulsan entradas vigentes (`CacheEntries` pegado a `maxEntries`); recién entonces considerar LRU real o prefetch.
- **Si `Hedged / Forwarded` pasa del 10 %** con upstreams del mismo proveedor: subir `hedgeDelay` a 150 o 200 ms antes de pensar en umbral adaptativo.
- **Si aparecen tormentas de reintentos** con upstreams caídos (`Failures` crece mucho más rápido que las consultas únicas): cachear el fallo final 2 s planos.
