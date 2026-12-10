# Una caché y un hedge aceleran dns-home

## Resumen ejecutivo

1. **Lo primero es una caché en memoria** (clave nombre+tipo+clase+DO+CD, máximo 10 000 entradas, TTL acotado a 5 s–3600 s). Cada acierto cambia unos 31 ms de ida y vuelta a 8.8.8.8 por menos de 1 ms en la LAN. Es la única mejora que puede hacer a dns-home más rápido que preguntar directo al upstream, que hoy es justo lo que no ocurre.
2. **Lo segundo es un hedge en lugar de la serie con 2 s.** Se pregunta a 8.8.8.8 y, si no responde en unos 150 ms, también a 9.9.9.9, con un plazo total de 1,5 s. En Wi-Fi esto baja la cola de 2 s a unos 250 ms y el castigo medio de unos 67 ms a unos 5–8 ms (estimación).
3. **Junto con el hedge hay que corregir tres puntos de seguridad del reenvío:** usar un ID nuevo hacia el upstream, validar la pregunta de la respuesta y anunciar EDNS de 1232 bytes. Son baratos y obligatorios antes de cachear nada.
4. **Después vienen serve-stale en modo RFC 8767** (temporizador de 1,8 s, TTL 30 s, antigüedad máxima 1 día) **y un prefetch opcional del 10 %**, que dan resiliencia ante caídas de la WAN.
5. **Todo debe medirse con contadores en memoria y dnspyre desde la LAN.** DoT, DoH, DoQ y Unbound no aportan velocidad en este escenario.

## Punto de partida: dns-home no añade valor porque no recuerda nada

dns-home tarda hoy entre 32 y 34 ms en nombres populares. La mediana de 8.8.8.8 es de 31 ms, así que el binario añade solo 1–3 ms (salto LAN más procesamiento) y no ahorra nada: **sin caché, un reenviador solo puede igualar al upstream, nunca superarlo**. La copia profunda del estado por consulta cuesta del orden de microsegundos (estimación, no medida en este código) y no explica la latencia.

Al leer `internal/resolver/resolver.go` aparecen tres hechos que el informe tiene en cuenta. Esto lo verificé en el código, no viene de las notas:

- **El mensaje del cliente se reenvía tal cual con `ExchangeContext`.** Eso significa que el ID de consulta del cliente y sus opciones EDNS viajan hacia el upstream sin cambios.
- **Los tiempos son 2 s por intento UDP, 3 s por TCP y un plazo global de 5 s.** Por eso, si se pierde un paquete hacia 8.8.8.8, se esperan 2 s completos antes de probar 9.9.9.9.
- **Nadie comprueba que la pregunta de la respuesta coincida con la consulta.**

Las mediciones del usuario fijan el resto del contexto. La ruta cableada a 8.8.8.8 tiene mediana de 31 ms y máximo de 83 ms; 9.9.9.9 tiene 59/67 ms; 1.1.1.1, 99/191 ms; y el módem del ISP, unos 3 s. **En Wi-Fi se pierde cerca de 1 de cada 30 paquetes, y cada pérdida cuesta 2 s.** Con una pérdida del 3,3 % y 2 s por pérdida, eso suma unos 67 ms a la media y deja un p97 de unos 2 s (estimación aritmética).

---

## 1. Caché en resolvedores de referencia

### Hallazgos

**La clave de caché.** Todas las implementaciones de referencia la forman con el QNAME en minúsculas, QTYPE y QCLASS. Se distinguen en cómo tratan los bits DNSSEC:

- CoreDNS mete el bit CD en la clave. El bit DO lo comprueba al servir, y con una entrada DO puede atender a clientes sin DO quitando los registros DNSSEC ([CoreDNS cache.go](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/cache.go)).
- dnsproxy pone DO en la clave y deja CD fuera ([dnsproxy cache.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/proxy/cache.go)).
- Blocky no cachea respuestas con CD ([Blocky caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go)).

**El TTL.** Todas guardan el TTL mínimo del mensaje, lo acotan y, en cada acierto, lo reescriben con el tiempo restante.

- CoreDNS usa por defecto un mínimo de 5 s y máximos de 3600 s (respuestas positivas) y 1800 s (negativas), y aclara que el tope nunca alarga un TTL ([CoreDNS cache README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)).
- Unbound usa `cache-min-ttl` 0, `cache-max-ttl` 86400 y `cache-max-negative-ttl` 3600, y advierte que subir el mínimo hace que lo cacheado diverja de lo que quiso el dueño de la zona ([unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html)).
- Knot Resolver 6.5.1 usa 5 s de mínimo y 1 día de máximo ([Knot cache](https://www.knot-resolver.cz/documentation/latest/config-cache.html)).

**La caché negativa** sigue RFC 2308: el TTL es el mínimo entre el TTL del SOA y su campo MINIMUM. RFC 2308 sugiere un tope de 1–3 h ([RFC 2308](https://www.rfc-editor.org/rfc/rfc2308); no la volví a consultar en esta sesión). Blocky, en cambio, usa 30 min fijos para NXDOMAIN ([Blocky docs](https://0xerr0r.github.io/blocky/latest/configuration/)).

**SERVFAIL.** RFC 9520 exige cachear los fallos de resolución (SERVFAIL, REFUSED, timeouts) durante al menos 1 s y como mucho 5 min, con back-off para los fallos persistentes ([RFC 9520 §3.2](https://www.rfc-editor.org/rfc/rfc9520.html)). CoreDNS los cachea 5 s por defecto ([CoreDNS cache README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)) y Blocky no los cachea ([Blocky caching_resolver.go](https://raw.githubusercontent.com/0xERR0R/blocky/main/resolver/caching_resolver.go)), lo que choca con el MUST de la RFC.

**Lo que no se cachea:** respuestas truncadas, mensajes sin pregunta, y NXDOMAIN o NODATA sin SOA ([CoreDNS cache.go](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/cache.go)). RFC 6891 prohíbe cachear el registro OPT ([RFC 6891](https://www.rfc-editor.org/rfc/rfc6891.txt)).

**Desalojo y tamaño.** CoreDNS usa por defecto 9984 entradas por caché, en 256 shards, con desalojo aleatorio por shard. Su documentación se contradice: en la sección `denial` habla de LRU ([CoreDNS cache README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)). Los demás tamaños por defecto:

- AdGuard Home: 4 MiB ([config.go](https://raw.githubusercontent.com/AdguardTeam/AdGuardHome/master/internal/home/config.go)).
- dnsproxy: 64 KiB ([README](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/README.md)).
- Unbound: 4 MB de caché de mensajes y 4 MB de RRsets. Su consumo real ronda 2–2,5 veces lo configurado ([Unbound performance](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/performance.html)).
- dnsmasq: 150 nombres ([dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)).
- Knot llama "más que suficiente" a 100 MB para uso personal ([Knot cache](https://www.knot-resolver.cz/documentation/latest/config-cache.html)).

**El tamaño de un hogar no está bien medido.** El único dato publicado es un caso de estudio de una casa con unas 580 000 consultas y 7461 dominios únicos en dos semanas, que no es un experimento controlado ([smarthomeperfected](https://www.smarthomeperfected.com/pi-hole-vs-adguard-home/)). **No encontré ninguna tasa de aciertos publicada para reenviadores domésticos.** En foros de Pi-hole se señala que la tasa depende sobre todo del patrón de re-consulta frente al TTL: un cliente que pregunta cada 2 min un nombre con TTL de 60 s falla siempre ([Pi-hole discourse](https://discourse.pi-hole.net/t/poor-dns-cache-utilisation-after-v5-upgrade/33084)).

### Comparación

| Opción | Beneficio | Costo | Complejidad | Riesgo |
|---|---|---|---|---|
| Sin caché (hoy) | Ninguno | Ninguno | Nula | Ningún dato obsoleto, pero 31 ms o más en cada consulta |
| Caché solo positiva | Aciertos por debajo de 1 ms | Unos MB de RAM | Baja | Mínimo, si se respetan los TTL |
| Positiva + negativa (RFC 2308) + SERVFAIL 5 s | También acelera typos y NXDOMAIN de rastreadores, y frena las tormentas contra upstreams caídos | Igual | Baja-media | Un NXDOMAIN cacheado retrasa un nombre recién creado hasta 30 min |
| Caché persistente en disco (estilo Knot) | Arranque en caliente | Escrituras en la SD | Media | Contradice la restricción de no escribir en la SD; descartar |

### Recomendación

Implementar una caché solo en memoria y mantener los nombres locales fuera de ella. Los nombres locales se resuelven antes de consultar la caché, así los cambios hechos en la UI se ven al instante. Valores sugeridos:

- **Clave:** QNAME en minúsculas + QTYPE + QCLASS + DO + CD. Sin ECS.
- **Capacidad:** 10 000 entradas, que es el valor por defecto de CoreDNS y deja al menos 5 veces de margen sobre lo que se estima que mantiene vivo un hogar.
- **TTL positivo:** el mínimo del mensaje, acotado a [5 s, 3600 s], restando el tiempo transcurrido en cada acierto y nunca por debajo de 1.
- **TTL negativo:** el mínimo entre el TTL del SOA y su MINIMUM, con tope de 1800 s. Si no hay SOA, no se cachea.
- **SERVFAIL, REFUSED y timeouts:** 5 s, sin reemplazar nunca una entrada positiva válida.
- **Qué no se guarda:** respuestas con TC, el registro OPT y respuestas con más de una pregunta.

**Memoria estimada:** entre 0,5 y 1,5 KB por entrada, es decir, 5–15 MB en el peor caso. No encontré cifras publicadas por entrada. Esto es una estimación.

**Ganancia esperada (estimación):** cada acierto ahorra unos 30 ms frente a la mediana de 8.8.8.8 y hasta 80 ms frente a su máximo. Con una tasa de aciertos H, la latencia media de lo reenviado baja aproximadamente a (1−H)·31 ms. La tasa de un hogar no está publicada; la cifra "habitualmente por encima del 50 %" es mi propia inferencia y debe medirse.

---

## 2. Librerías de caché en Go frente a un map

### Hallazgos

Revisé las alternativas con la API de GitHub el 2026-12-07.

**otter v2** (maypok86) es la más limpia: expiración por entrada mediante `ExpiryCalculator`, ninguna dependencia de ejecución y la versión v2.4.0 del 2026-10-19 ([otter](https://github.com/maypok86/otter)).

**Las demás no encajan bien con DNS:**

- **golang-lru/v2 `expirable`** usa un único TTL para toda la caché, y DNS necesita uno por respuesta ([expirable_lru.go](https://github.com/hashicorp/golang-lru/blob/main/expirable/expirable_lru.go)).
- **ristretto v2** puede descartar escrituras: "If it returns true, there's still a chance it could be dropped". Además arrastra cuatro dependencias ([ristretto cache.go](https://github.com/dgraph-io/ristretto/blob/main/cache.go)).
- **ttlcache v3.4.1** extiende la expiración en cada `Get` por defecto, lo que es incorrecto para DNS ([ttlcache](https://github.com/jellydator/ttlcache)).
- **theine-go** depende de xxh3, x/sync y x/sys ([theine-go](https://github.com/Yiling-J/theine-go)).

**Ningún reenviador de referencia usa estas librerías.** CoreDNS tiene su propia caché fragmentada ([CoreDNS cache README](https://github.com/coredns/coredns/blob/master/plugin/cache/README.md)). Blocky usa su `expiration-cache` ([blocky go.mod](https://github.com/0xERR0R/blocky/blob/main/go.mod)). dnsproxy guarda los mensajes empaquetados en una caché de bytes ([dnsproxy cache.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/cache.go)).

**No existe un paquete de caché DNS reutilizable y pequeño:**

- La caché de CoreDNS está atada a su cadena de plugins.
- La de dnsproxy no es exportada, y el módulo arrastra quic-go, dnscrypt y gonum ([dnsproxy go.mod](https://github.com/AdguardTeam/dnsproxy/blob/master/go.mod)).
- Blocky es una aplicación que trae gorm, pgx y redis ([blocky go.mod](https://github.com/0xERR0R/blocky/blob/main/go.mod)).

**Sobre miekg/dns:** v1 está en mantenimiento ("will only see specific fixes", "at some point this repo will be archived"). v2 vive en codeberg.org/miekg/dns, va por v0.6.153 (2026-12-02) y prevé su v1.0 "2028?" ([miekg/dns](https://github.com/miekg/dns), [codeberg v2](https://pkg.go.dev/codeberg.org/miekg/dns)).

### Comparación

| Opción | Beneficio | Costo | Complejidad | Riesgo |
|---|---|---|---|---|
| map + `sync.Mutex` + expiración perezosa + barrido periódico | Sin dependencias; control total del TTL | Unas pocas cientos de líneas con tests | Baja | Errores propios en casos borde, que se mitigan copiando las reglas de CoreDNS y Blocky |
| otter v2 | W-TinyLFU y expiración por entrada | Una dependencia sin transitivas | Baja | Su ventaja de tasa de aciertos solo pesa si la caché es menor que el conjunto de trabajo, y aquí no lo es |
| ristretto v2 | Alto rendimiento | Cuatro dependencias; pensada para cachés de GB | Media | Escrituras descartadas en silencio; tests frágiles |
| golang-lru `expirable` | Conocida | Una dependencia | Baja | Un solo TTL global: no sirve |
| Importar la caché de CoreDNS o dnsproxy | Código probado | Grafo de dependencias multiplicado | Alta | No es reutilizable de forma aislada |

### Recomendación

**Map protegido por mutex con stdlib.** Un hogar genera decenas de QPS como mucho, y un mutex aguanta millones de operaciones por segundo (inferencia). Conviene guardar los bytes empaquetados más el instante de inserción, como hace dnsproxy. Así no se comparten `*dns.Msg` mutables entre goroutines y una futura migración a miekg/dns v2 toca menos código.

Desalojo: primero las entradas expiradas (respetando la ventana de serve-stale); si sigue lleno, cualquiera. Un LRU no aporta nada medible con 10 000 entradas en un hogar (estimación).

Si más adelante se quiere una librería, otter v2 es la única justificable. **No hay que migrar a miekg/dns v2 ahora**: es pre-1.0, y CoreDNS, dnsproxy y Blocky siguen en v1.

---

## 3. Estrategia de upstreams

### Hallazgos

**Hay dos familias de estrategias.**

**Las que hacen carrera entre upstreams:**

- dnsproxy `parallel` devuelve la primera respuesta que no sea SERVFAIL. NXDOMAIN y REFUSED cuentan como éxito ([dnsproxy parallel.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/upstream/parallel.go)).
- dnsmasq `--all-servers` ([dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)).
- Blocky `parallel_best`, que es su modo por defecto: elige 2 resolvedores ponderados al azar y devuelve el más rápido ([Blocky docs](https://0xerr0r.github.io/blocky/latest/configuration/)).

**Las de conmutación por timeout:** CoreDNS (`read_timeout` 2 s por defecto), Blocky `strict` y el modo por defecto de dnsmasq. **Todas heredan su timeout por intento como bloqueo:** 2 s en CoreDNS y Blocky ([CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)), y el reintento opcional de dnsmasq empieza en 1000 ms ([dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)).

**Cómo eligen el upstream más rápido según su historial:**

- **Unbound** guarda RTT por IP durante 15 min, elige al azar dentro de una banda de 400 ms, asume 376 ms para un servidor desconocido y duplica el timeout de un servidor cada vez que falla ([Unbound server selection](https://unbound.docs.nlnetlabs.nl/en/latest/reference/history/info-timeout-server-selection.html)).
- **dnsproxy `load_balance`** pondera con 1/RTT medio. Es un promedio acumulado sin decaimiento, que nunca olvida ([dnsproxy exchange.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/proxy/exchange.go)).
- **dnscrypt-proxy** usa EWMA y "power of two choices" ([wiki espejo](https://github-wiki-see.page/m/DNSCrypt/dnscrypt-proxy/wiki/Load-Balancing-Options)).
- **dnsmasq** vuelve a hacer correr a todos sus servidores cada 50 consultas o cada 20 s ([Kelley 2019](https://lists.thekelleys.org.uk/pipermail/dnsmasq-discuss/2019q4/013616.html)). Hay fuentes de 2018 que dicen 10 s ([2018](https://lists.thekelleys.org.uk/pipermail/dnsmasq-discuss/2018q2/012255.html)).

**Hedging.** "The Tail at Scale" retrasa la petición secundaria hasta que la primera supera su p95. En BigTable, un hedge a los 10 ms bajó la cola de 1800 ms a 74 ms con solo un 2 % más de peticiones ([resumen Acolyer](https://blog.acolyer.org/2015/01/15/the-tail-at-scale/)). **Contradicción:** los resúmenes secundarios no coinciden en si esa cola era p99 o p99.9 ([warrenqi](https://warrenqi.github.io/2020/03/28/tail-at-scale.html)), y no pude leer el artículo original porque CACM devolvió 403. **No encontré ningún estudio de hedging específico para reenviadores DNS.**

**Rcodes.**

- CoreDNS solo conmuta con los rcodes que se configuren (típicamente SERVFAIL y REFUSED), y si ya probó todos los upstreams devuelve la última respuesta ([CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)).
- dnsmasq vuelve a sondear a todos sus servidores tras un SERVFAIL o un REFUSED ([Pi-hole discourse](https://discourse.pi-hole.net/t/the-way-dnsmasq-choses-its-favor-forward-destination/8647)).
- RFC 9520 pide no reintentar el mismo servidor por el mismo transporte más de dos veces ([RFC 9520 §3.1](https://www.rfc-editor.org/rfc/rfc9520.html)).

**Contradicción en CoreDNS:** su README documenta `read_timeout` como opción configurable y en otra parte dice que "the read timeout is static at 2s".

### Comparación

| Opción | Beneficio | Costo (carga extra) | Complejidad | Riesgo |
|---|---|---|---|---|
| Serie con 2 s por intento (hoy) | Simple | 1× | Nula | Bloqueo de 2 s en cada pérdida; p97 de unos 2 s en Wi-Fi |
| Bajar el timeout a 500 ms–1 s y mantener la serie | Recorta el bloqueo a la mitad o a un cuarto | Unos pocos reintentos | Muy baja | Sigue esperando entero cada pérdida |
| Hedge a unos 150 ms (o 3× EWMA, acotado a 50–300 ms) | Cola de unos 250 ms; media casi igual a la mediana | Aprox. 1,05× (estimación) | Baja-media | Mínimo |
| Carrera de 2 (estilo Blocky) | Cola mínima; la media se vuelve min(31, 59) | 2× | Baja | Ambos proveedores ven todas las consultas |
| Carrera a todos (dnsproxy `parallel`) | Igual que la de 2 | N× | Baja | Más privacidad expuesta y más carga, sin ganancia extra |
| El más rápido según historial (EWMA) + hedge | Se adapta si cambia el PoP anycast | Igual que el hedge más sondeos | Media | Oscilación si no hay margen de histéresis |

### Recomendación

**Hedge adaptativo.** Primero se pregunta al upstream con mejor EWMA de RTT (alfa entre 0,1 y 0,2). Si no responde en 3× su EWMA, acotado entre **50 y 300 ms** (unos **150 ms** con los datos actuales), se lanza la misma consulta al segundo upstream y se usa la primera respuesta aceptable.

- **Upstream sin historial:** asumir unos 376 ms, como Unbound.
- **Reenvío al primario:** si a los unos **500 ms** no ha contestado, reenviarle la consulta una vez más.
- **Plazo global:** **1,5 s**. Si se agota, SERVFAIL, que se cachea 5 s.
- **Respuestas finales:** NOERROR (incluido NODATA) y NXDOMAIN se devuelven de inmediato.
- **Respuestas de fallo:** SERVFAIL y REFUSED cuentan como fallo de ese upstream y **disparan el hedge en el acto**. FORMERR no se devuelve mientras otro upstream pueda responder (inferencia; no verifiqué qué hace dnsproxy con FORMERR).
- **Lista de upstreams:** 8.8.8.8 (y opcionalmente 8.8.4.4), luego 9.9.9.9, y 1.1.1.1 como tercero. **El ISP, nunca.**
- **Reordenar** solo cuando otro upstream sea al menos un 20 % o 10 ms mejor. Los castigos por fallo se olvidan a los 15 min.

**Ganancia esperada (estimación a partir de las mediciones del usuario):** en Wi-Fi el castigo medio por pérdidas baja de unos 67 ms a unos 5–8 ms, y el p97 baja de unos 2000 ms a unos 250 ms. En cable la mejora es marginal en la media y fuerte en la cola. La carga extra es de alrededor del 5 %.

---

## 4. Serve-stale y prefetch

### Hallazgos

**Qué dice RFC 8767:** el TTL de una respuesta obsoleta debe ser mayor que 0, y se recomienda 30 s. El temporizador de respuesta al cliente es de 1,8 s. La antigüedad máxima es de 1 a 3 días. El servidor fallido no se vuelve a comprobar más de una vez cada 30 s, ni menos de una vez cada 5 min ([RFC 8767](https://www.rfc-editor.org/rfc/rfc8767.html)).

**Riesgos que enumera la RFC:**

- fallos de validación DNSSEC por firmas caducadas;
- registros que siguen vivos después de que la autoridad los retiró;
- certificados validados por dominio emitidos de forma fraudulenta a direcciones obsoletas;
- mezcla de CNAME obsoletos con datos frescos.

**Implementaciones:**

- **Unbound:** `serve-expired-ttl` 86400, `serve-expired-reply-ttl` 30 y `client-timeout` de 1800 ms por defecto desde la 1.23.0. Llama a este "modo RFC" "the safer default" y no recomienda combinarlo con prefetch ([Unbound serve-stale](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/serve-stale.html)).
- **CoreDNS:** `serve_stale` 1h por defecto, en modo `immediate` ([CoreDNS cache README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)).
- **dnsproxy / AdGuard Home ("optimistic cache"):** el código y el README dicen TTL de 30 s y antigüedad máxima de 12 h ([dnsproxy README](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/README.md), [config.go](https://raw.githubusercontent.com/AdguardTeam/AdGuardHome/master/internal/home/config.go)).
- **dnsmasq:** `--use-stale-cache`, con 1 día por defecto ([dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)).
- **Knot Resolver:** 1 día, tras unos 4 s de fallo ([Knot serve-stale](https://www.knot-resolver.cz/documentation/latest/config-serve-stale.html)).

**Contradicciones entre fuentes:**

- La wiki de AdGuard Home dice que el TTL optimista pasó a 10 s en v0.108.0-b.5 ([wiki](https://github.com/AdguardTeam/AdGuardHome/wiki/Configuration)), pero el código consultado dice 30 s.
- Para el TTL de las respuestas obsoletas de CoreDNS, coredns.io dice 0 ([coredns.io](https://coredns.io/plugins/cache/)), mientras que el README de GitHub dice que RESPONSE_TTL vale 0 por defecto pero que la RFC recomienda 30.

**Prefetch:**

- **Unbound** refresca cuando llega un acierto en el último 10 % del TTL y estima "about 10 percent more traffic" ([unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html)).
- **CoreDNS** permite configurar umbral, ventana de 1 min y porcentaje (10 % por defecto) ([CoreDNS cache README](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md)).
- **Blocky** usa 5 consultas en 2 h. Su documentación es inconsistente: la tabla dice "2h" y el ejemplo YAML dice "120" ([Blocky docs](https://0xerr0r.github.io/blocky/latest/configuration/)).

**No encontré ninguna medición publicada de la mejora en tasa de aciertos que da el prefetch en redes pequeñas.**

### Comparación

| Opción | Beneficio | Costo | Complejidad | Riesgo |
|---|---|---|---|---|
| Serve-stale en modo RFC (respaldo a los 1,8 s) | Si cae la WAN o los upstreams, los nombres conocidos siguen resolviendo | Guardar entradas hasta 1 día después de expirar (unos pocos miles más) | Media | Bajo: solo sirve datos obsoletos cuando todo falla |
| Serve-stale inmediato (optimista) | Elimina los 30–60 ms de cada fallo por expiración | Igual | Media | El primer cliente tras la expiración recibe datos viejos; afecta a CDNs y registros de failover |
| Prefetch del 10 % en acierto | Mantiene calientes los nombres populares | Aprox. +10 % de consultas al upstream | Baja-media | Pocas consultas extra; Unbound no lo recomienda junto al modo RFC |
| Nada | Ninguno | Ninguno | Nula | Cada caída de la WAN se convierte en SERVFAIL para todo |

### Recomendación

**Serve-stale en modo RFC**, con estos valores:

- temporizador de **1,8 s**;
- TTL de la respuesta obsoleta: **30 s**, sin superar nunca el original;
- antigüedad máxima: **1 día**;
- reintento del fallo cada **30 s**;
- un SERVFAIL nunca reemplaza un positivo obsoleto (equivalente a `prefer_positive`).

Con upstreams cuyo máximo medido es 83 ms, el temporizador de 1,8 s solo actúa en caídas reales. Es una ganancia de resiliencia, no de milisegundos en el día a día.

Como modo opcional, **prefetch en acierto cuando quede menos del 10 % del TTL, solo para TTL de al menos 10 s y con un refresco en vuelo por clave.** Unbound los ve como mecanismos alternativos, pero en un hogar ambos son baratos. Si se quiere elegir uno solo para la velocidad, el prefetch es el que recorta milisegundos.

**Ganancia esperada:** el prefetch convierte en aciertos los fallos por expiración de los nombres populares, unos 30 ms cada uno. No encontré ninguna fuente que diga qué fracción de fallos evita; es una estimación. Serve-stale lleva las respuestas durante una caída de la WAN de SERVFAIL a "respuesta en ≤1,8 s".

---

## 5. Transporte

### Hallazgos

**Lo que dicen las RFC:**

- RFC 7766 pide reutilizar conexiones TCP y hacer pipelining de consultas ([RFC 7766](https://www.rfc-editor.org/rfc/rfc7766.html)).
- RFC 7858 pide reutilizar una sola conexión DoT ([RFC 7858](https://www.rfc-editor.org/rfc/rfc7858.txt)).
- RFC 8484 recomienda HTTP/2 como mínimo para DoH ([RFC 8484](https://www.rfc-editor.org/rfc/rfc8484.txt)).

**Lo que dicen las mediciones:**

- **Böttger et al. (IMC 2019):** en un testbed local, UDP, TLS y HTTP/2 resuelven todos en 1–10 ms. DoH usa unas 30 veces más bytes que UDP, o unas 4 con conexión persistente. TLS y HTTP/1.1 sufren bloqueo de cabeza de línea; UDP y HTTP/2 no ([APNIC](https://blog.apnic.net/2019/12/06/is-new-always-better-udp-vs-doh/), [arXiv 1909.06192](https://arxiv.org/abs/1909.06192)).
- **Doan et al. (PAM 2021, 3200 sondas RIPE Atlas domésticas):** DoT fue entre 100 ms y 1 s más lento por los handshakes, porque Atlas no reutiliza conexiones. Las tasas de fallo fueron del 22,9 % para DoT frente al 7,9 % para Do53. En Google y Cloudflare la diferencia fue de solo unos 0,5 puntos. El resumen de APNIC trae cifras base que parecen inconsistentes entre sí ([APNIC](https://blog.apnic.net/2021/04/13/measuring-dns-over-tls-from-the-edge/), [PDF](https://home.cit.tum.de/~doan/2021-pam-paper.pdf)).
- **Hounsel et al. (WWW 2020):** en redes con pérdidas, DoT o DoH a veces cargaron páginas más rápido gracias a las retransmisiones de TCP. A medida que la red empeoraba, DoH llegó a ser hasta 1 s más lento ([arXiv 1907.08089](https://arxiv.org/abs/1907.08089)). Lo tomé de resúmenes, no del PDF completo.

**Contradicción:** Hounsel y Doan no coinciden sobre el comportamiento de DoT con pérdidas. La diferencia se explica sobre todo por la reutilización de conexiones (inferencia).

**Soporte en las librerías:**

- miekg/dns v1.1.74 soporta DoT (`tcp-tls`) y la reutilización de conexiones con `ExchangeWithConn`, pero no DoH ([client.go](https://raw.githubusercontent.com/miekg/dns/master/client.go)).
- DoH sí puede hacerse con `net/http` de la stdlib.
- DoQ necesitaría quic-go. **No verifiqué si Go 1.26/1.27 incluye QUIC en la stdlib.**

**No encontré benchmarks de 2024–2026 de DoT o DoH con conexión caliente desde redes domésticas.**

### Comparación

| Opción | Latencia estimada a 8.8.8.8 | Costo | Complejidad | Riesgo |
|---|---|---|---|---|
| UDP con socket por consulta (hoy) | unos 31 ms | Mínimo | Nula | Pérdidas en Wi-Fi (que cubre el hedge) |
| TCP persistente | unos 31 ms en caliente; unos 62 ms en frío | Mantener la conexión | Media | Bloqueo de cabeza de línea; peor resistencia a envenenamiento si sustituye a UDP |
| DoT persistente | unos 31 ms más un poco en caliente; unos 93 ms en frío con TLS 1.3 | Mantener la conexión y reconectar | Media | Los servidores cierran conexiones inactivas (no verificado) |
| DoH HTTP/2 | Similar a DoT en caliente | Unas 4× más bytes | Media (solo stdlib) | Más fallos en mediciones antiguas |
| DoQ | Desconocida para este caso | Dependencia de quic-go | Alta | Una dependencia nueva sin ganancia demostrada |

Las cifras en frío y en caliente son estimaciones calculadas como n RTT con un RTT de 31 ms.

### Recomendación

**Mantener UDP con hedge como camino principal**, con un socket conectado nuevo por consulta (esto conserva la aleatoriedad de puerto, ver la sección 6) y caer a TCP cuando llegue TC.

DoT solo vale la pena si se busca privacidad o si la Pi tiene que seguir en Wi-Fi y las pérdidas persisten. En ese caso: **una conexión persistente por upstream, con un idle de al menos 60 s o una consulta de keep-alive, y UDP como respaldo.** No hay que implementar DoQ.

**Ganancia esperada: cero o negativa en velocidad.** Lo más eficaz contra las pérdidas en Wi-Fi es cablear la Pi; esto es una inferencia, porque las pérdidas medidas solo aparecieron en Wi-Fi.

---

## 6. Protecciones

### Hallazgos

**IDs y validación de respuestas en miekg/dns v1.** `Id()` usa `crypto/rand` ([msg.go](https://github.com/miekg/dns/blob/master/msg.go)). En UDP, la librería descarta las respuestas con un ID distinto, **pero nunca comprueba la sección de pregunta** ([client.go](https://github.com/miekg/dns/blob/master/client.go)).

**Lo que hacen las referencias:**

- **CoreDNS** guarda el ID del cliente, usa `dns.Id()` hacia el upstream y lo restaura al responder ([connect.go](https://github.com/coredns/coredns/blob/master/plugin/pkg/proxy/connect.go)). También exige con `Match` que haya una sola pregunta, el bit QR y que nombre, tipo y clase coincidan; si no, responde FORMERR y no cachea ([forward.go](https://github.com/coredns/coredns/blob/master/plugin/forward/forward.go), [request.go](https://github.com/coredns/coredns/blob/master/request/request.go)).
- **Blocky** compara las preguntas con `EqualFold` y, si no coinciden, reintenta por TCP ([Blocky resolver](https://github.com/0xERR0R/blocky/tree/main/resolver)).

**RFC 5452 obliga** a comprobar dirección, puerto, ID, nombre, clase y tipo, y a usar un puerto de origen e ID impredecibles ([RFC 5452](https://www.rfc-editor.org/rfc/rfc5452.txt)). **Hoy dns-home reenvía con el ID del cliente** (lo vi en el código). Un cliente de la LAN puede usar IDs predecibles.

**Coalescencia.** dnsproxy la activa por defecto ("used to mitigate the cache poisoning attacks by tracking identical requests") ([config.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/config.go)) y entrega a cada cliente en espera su propia copia de la respuesta, con su ID ([pending.go](https://github.com/AdguardTeam/dnsproxy/blob/master/proxy/pending.go)). CoreDNS y Blocky no coalescen las consultas reenviadas. `golang.org/x/sync` no está en el go.mod de dns-home.

**Límite de concurrencia.** CoreDNS ofrece `max_concurrent`, desactivado por defecto: por encima del límite responde REFUSED y presupuesta unos 2 KB por consulta en vuelo ([CoreDNS forward README](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md)).

**EDNS0 y truncado.**

- DNS Flag Day 2020 fija **1232 bytes** como tamaño seguro de búfer ([dnsflagday 2020](https://www.dnsflagday.net/2020/)).
- RFC 6891 dice que EDNS es salto a salto y que el OPT no se cachea ni se reenvía ([RFC 6891](https://www.rfc-editor.org/rfc/rfc6891.txt)).
- Blocky anuncia 1232 hacia el upstream sin importar lo que pidió el cliente, conserva el bit DO y quita el OPT de la respuesta si el cliente no envió EDNS ([upstream_resolver.go](https://github.com/0xERR0R/blocky/blob/main/resolver/upstream_resolver.go)).
- CoreDNS, en cambio, copia el tamaño del cliente ([connect.go](https://github.com/coredns/coredns/blob/master/plugin/pkg/proxy/connect.go)).

**Contradicción de diseño:** Blocky usa 1232 fijo y CoreDNS refleja el tamaño del cliente. El enfoque de Blocky es mejor para una caché compartida.

### Comparación

| Protección | Beneficio | Costo | Complejidad | Riesgo de no hacerla |
|---|---|---|---|---|
| ID nuevo hacia el upstream y restaurar el del cliente | Cumple RFC 5452 | Insignificante | Muy baja | Envenenamiento más fácil, sobre todo con caché |
| Validar la pregunta (nombre sin distinguir mayúsculas, tipo, clase, una sola pregunta, QR) | Rechaza respuestas falsas o cruzadas | Insignificante | Muy baja | Cachear basura |
| Coalescencia (map de vuelos en curso con stdlib) | Menos tráfico; quita la ventana "birthday" | Unas 30 líneas | Baja | Ráfagas idénticas multiplican las consultas |
| Límite de vuelos de unos 256 (REFUSED por encima) | Contiene a un IoT descontrolado | Insignificante | Baja | Agotar goroutines y sockets |
| EDNS 1232 hacia el upstream, OPT reconstruido por cliente, truncado según el búfer del cliente | Evita fragmentación y fugas de OPT | Bajo | Media | Respuestas fragmentadas; TC inesperados |
| 0x20 (mayúsculas aleatorias) | Más entropía | Bajo | Media | Compatibilidad incierta; ni CoreDNS ni Blocky lo usan |

### Recomendación

**Hacer las cinco primeras; 0x20 no.** Valores sugeridos:

- **ID:** nuevo por cada consulta al upstream.
- **Validación:** pregunta idéntica sin distinguir mayúsculas. Si no coincide, la respuesta se descarta y se prueba el siguiente upstream.
- **Clave de coalescencia:** la misma que la de la caché. El vuelo usa su propio contexto con el plazo de 1,5 s, nunca el del cliente líder.
- **Límite:** **256** intercambios de upstream en vuelo. Una carrera ocupa dos.
- **EDNS:** **1232** hacia el upstream, conservando DO y CD y sin reenviar cookies ni ECS.
- **Caché:** solo respuestas completas, nunca las que llegan con TC.

Estas medidas no dan milisegundos, pero son la condición para que la caché no se convierta en un vector de envenenamiento. Conviene mantener un socket UDP conectado por consulta, porque así el kernel asigna un puerto efímero aleatorio. Que Raspberry Pi OS aleatoriza los puertos es algo ampliamente documentado, pero no lo verifiqué en una fuente primaria.

---

## 7. Métricas y benchmarks

### Hallazgos

**Qué exponen otros productos:**

- **Blocky:** totales de consultas, histogramas de duración, aciertos y fallos de caché y prefetch ([Blocky Prometheus](https://0xerr0r.github.io/blocky/main/prometheus_grafana)).
- **CoreDNS:** aciertos, entradas, prefetch, respuestas obsoletas servidas y desalojos ([CoreDNS cache](https://coredns.io/plugins/cache/)).
- **AdGuard Home:** muestra en su propia UI las respuestas por upstream y el tiempo medio de cada uno ([CHANGELOG](https://www.github.com/AdguardTeam/AdGuardHome/blob/ce9bb588ed7b8f5f63ca707d9ca1a0bd039afca1/CHANGELOG.md)).

**Herramientas de benchmark:**

- **dnspyre** v3.12.0 (2026-08-08): UDP, TCP, DoT, DoH y DoQ, listas de consultas ponderadas e histogramas ([dnspyre](https://github.com/Tantalor93/dnspyre)).
- **flamethrower**, ahora mantenido por DNS-OARC y con actividad en noviembre de 2026 ([flamethrower](https://github.com/DNS-OARC/flamethrower)).
- **dnsperf/resperf** 2.16.0, pensados para encontrar el punto de saturación ([DNS-OARC dnsperf](https://www.dns-oarc.net/tools/dnsperf)).
- **Pi-hole** publica una metodología de benchmark sin cifras comparativas ([Pi-hole benchmark](https://docs.pi-hole.net/guides/misc/benchmark/)).

**No encontré datos representativos de consultas por dispositivo ni de tasas de aciertos domésticas.** Solo hay anécdotas, como un router con 50–80 000 consultas al día ([Pi-hole](https://pi-hole.net/?p=20379)). Tampoco confirmé qué percentiles imprime dnspyre.

### Comparación

| Opción | Beneficio | Costo | Complejidad | Riesgo |
|---|---|---|---|---|
| Contadores atómicos y anillo de latencias por upstream, mostrados en la UI | Mide la tasa de aciertos y la latencia real sin escribir en la SD | Unos KB de RAM | Baja | Se pierden al reiniciar (aceptable) |
| Endpoint Prometheus | Ecosistema Grafana | Una dependencia | Media | Contradice la preferencia por pocas dependencias |
| Logs por consulta | Diagnóstico detallado | Escrituras en la SD | Baja | Desgasta la SD |
| dnspyre o flamethrower desde la LAN | Percentiles reproducibles | Ninguno en la Pi | Baja | Ninguno |
| dig en bucle | Comprobaciones puntuales | Ninguno | Muy baja | Muestra poco representativa |

### Recomendación

**Contadores en memoria visibles en la UI:**

- consultas por resultado: local, NXDOMAIN local, acierto, obsoleta servida, reenviada, SERVFAIL;
- por upstream: peticiones, timeouts, hedges disparados y p50, p95 y p99 sobre las últimas **1024** muestras;
- tasa de aciertos;
- top 10 de clientes y de nombres.

**Metodología:**

- Construir una lista con los nombres reales más consultados del hogar.
- Correr dnspyre desde un equipo cableado, no desde la Pi.
- Hacer una tanda en frío (tras reiniciar) y otra en caliente, de 5 minutos cada una con concurrencia 4.
- Usar como base la misma lista directa contra 8.8.8.8.
- Comparar p50, p95, p99 y número de errores, nunca medias.
- Para probar la resiliencia, simular pérdidas con `tc netem` en la Pi (aproximadamente 3 %) y desconectar la WAN.

---

## 8. Cuándo conviene Unbound detrás del binario

### Hallazgos

**La guía de Pi-hole** instala Unbound en 127.0.0.1:5335 con prefetch, 1 hilo, EDNS 1232 y `so-rcvbuf` de 1 MB, lo que exige subir `net.core.rmem_max`. Advierte que, en modo recursivo, la primera consulta "may take up to a second (or even more if you're also using DNSSEC)". También describe problemas de mantenimiento: `unbound-resolvconf.service` en Debian Bullseye o posterior, ISPs que interceptan el puerto 53 y CG-NAT que corta el DNS sobre TCP ([Pi-hole unbound](https://docs.pi-hole.net/guides/dns/unbound/)).

**Memoria:** el consumo real de Unbound ronda 2–2,5 veces el tamaño configurado de caché ([Unbound performance](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/performance.html)). **No encontré mediciones publicadas de RSS de Unbound en una Pi.** Mi estimación es de 10–30 MB.

### Comparación

| Opción | Beneficio | Costo | Complejidad | Riesgo |
|---|---|---|---|---|
| Caché propia en Go | La mayor parte de la ganancia; métricas en la UI; un solo binario | Código propio | Media | Bugs propios |
| Unbound en modo forwarding (DoT a público) | Caché, serve-stale y prefetch maduros; cifrado | Segundo paquete, configuración y fallo posible | Media | Un nuevo punto único de fallo si es el único upstream |
| Unbound recursivo | Privacidad y validación DNSSEC | Fallos en frío de cientos de ms a más de 1 s | Media-alta | Más lento en nombres nuevos; problemas con CG-NAT |
| dnsmasq como backend | Ligero | Choca con el puerto 53 por defecto; caché de 150 nombres | Media | Conflictos de puertos |

### Recomendación

**No incorporar Unbound** mientras las prioridades sean velocidad y un solo binario. Un recursivo es más lento en frío y dns-home no valida DNSSEC. Unbound solo vale la pena si se quieren recursión, validación DNSSEC o RFC 8198 (que exige validación ([RFC 8198](https://www.rfc-editor.org/rfc/rfc8198))) sin escribirlas.

En ese caso, lo justo es documentar el patrón: upstream `127.0.0.1:5335` más un upstream público de respaldo. No hace falta incluirlo en el instalador.

---

## 9. Otras técnicas

**Respuestas inmediatas a AAAA y HTTPS (tipo 65) de nombres locales.** RFC 8305 hace que el cliente envíe AAAA y A casi a la vez y espere AAAA un retardo de resolución de unos 50 ms ([RFC 8305](https://www.rfc-editor.org/rfc/rfc8305)). Para un nombre local sin IPv6 hay que responder AAAA y HTTPS al instante con NOERROR vacío y el SOA en autoridad. **Si se reenvían o se responden tarde, el cliente paga hasta 50 ms o más** (estimación). Con qué frecuencia piden los clientes HTTPS para nombres de la LAN no lo verifiqué.

**TTL local.** dnsmasq responde a los nombres locales con TTL 0 por defecto ([dnsmasq man](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)). El valor actual de 60 s es razonable, porque **los cambios en la UI son inmediatos en el servidor pero no en los clientes que ya tienen la respuesta en caché**. Propuesta (estimación):

- 60 s para dispositivos por MAC;
- hasta 300 s para IPs estáticas y para los servicios que resuelven a la propia dns-home;
- SOA MINIMUM de 10–30 s para NXDOMAIN locales, para que un dispositivo recién registrado resuelva pronto.

**Contradicciones sobre cachés de cliente:**

- Un artículo de 2018–2019 dice que Android ignora el TTL, pero el código de AOSP usa el TTL mínimo ([ctrl.blog](https://www.ctrl.blog/entry/dns-client-ttl.html) frente a [AOSP res_cache.cpp](https://android.googlesource.com/platform/packages/modules/DnsResolver/+/refs/heads/android14-platform-release/res_cache.cpp)).
- Para la caché negativa de Windows, unas fuentes dan 300 s por defecto y otras 900 s ([Microsoft](https://learn.microsoft.com/en-us/previous-versions/windows/it-pro/windows-2000-server/cc959517(v=technet.10)), [ITPro](https://itprotoday.com/microsoft-windows/controlling-positive-and-negative-caching)).

**Copia profunda frente a snapshot atómico.** Publicar un estado inmutable con `atomic.Pointer` (Go 1.19+) elimina la asignación por consulta y mantiene los cambios de la UI inmediatos, porque el puntero se intercambia tras cada guardado ([sync/atomic](https://pkg.go.dev/sync/atomic)). La ganancia es de microsegundos (estimación). Vale como limpieza, no como optimización.

**Lo que no vale la pena a esta escala:**

- **SO_REUSEPORT y SO_RCVBUF:** solo importan a decenas de miles de QPS ([miekg/dns server.go](https://github.com/miekg/dns/blob/master/server.go)).
- **GOGC:** no merece la pena tocarlo. Un GOMEMLIMIT de 64–128 MB es inocuo ([Go GC guide](https://go.dev/doc/gc-guide)).
- **ECS:** RFC 7871 recomienda tenerlo desactivado y advierte que la fragmentación de la caché "is very likely to defeat most latency benefits" ([RFC 7871](https://www.rfc-editor.org/rfc/rfc7871)).

**Bloqueo de anuncios.** Acelera las páginas, porque se informa de un 20–50 % de consultas bloqueadas ([Pi-hole discourse](https://discourse.pi-hole.net/t/is-47-blocked-queries-normal-and-normal-for-constant-calls-home-by-unused-services/49065)). Pero cambia el alcance del producto.

| Técnica | Beneficio | Costo | Complejidad | Riesgo |
|---|---|---|---|---|
| AAAA y HTTPS locales inmediatos | Evita hasta unos 50 ms por nombre local | Ninguno | Muy baja | Ninguno |
| TTL local diferenciado + SOA corto en NXDOMAIN | Menos re-consultas; altas visibles antes | Ninguno | Baja | Los cambios tardan hasta un TTL en llegar a los clientes |
| Snapshot atómico | Microsegundos; código más simple | Disciplina de inmutabilidad | Baja | Mutar el snapshot por error |
| SO_REUSEPORT, SO_RCVBUF, GOGC | Ninguno medible | Bajo | Baja | Puede ocultar un proceso duplicado escuchando en el puerto |
| Bloqueo de anuncios | Páginas más rápidas | Listas de decenas de MB; falsos positivos | Alta | Cambia el alcance del producto |

---

## Plan por fases

Las fases están ordenadas por impacto dividido por esfuerzo. Los umbrales de aceptación son objetivos propuestos (estimaciones) y se miden con la metodología de la sección 7.

| Fase | Contenido | Esfuerzo | Criterio de aceptación |
|---|---|---|---|
| 0. Medir | Contadores en memoria y percentiles por upstream en la UI; línea base con dnspyre (frío y caliente) y directa contra 8.8.8.8 | Bajo | Línea base registrada de p50, p95, p99 y errores; los contadores cuadran con el número de consultas enviadas |
| 1. Reenvío correcto y hedge | ID nuevo y restaurado; validación de pregunta; EDNS 1232 y OPT por cliente; hedge a 3× EWMA (50–300 ms); reenvío al primario a 500 ms; plazo de 1,5 s; SERVFAIL y REFUSED disparan el hedge; quitar al ISP | Medio | Con netem al 3 % de pérdida: p99 reenviado ≤ 300 ms y ninguna respuesta por encima de 1,5 s. Con 8.8.8.8 bloqueado: 0 SERVFAIL y p50 ≤ 70 ms. Carga extra ≤ 10 % sin pérdidas |
| 2. Caché y coalescencia | Caché de 10 000 entradas en memoria (TTL [5 s, 3600 s], negativa con tope de 1800 s, SERVFAIL 5 s); coalescencia; límite de 256 vuelos | Medio | p50 en caliente ≤ 3 ms desde la LAN; tasa de aciertos medida y publicada (objetivo ≥ 50 % tras 1 h, estimación); RSS +20 MB como máximo; los cambios de la UI se ven en la siguiente consulta al servidor |
| 3. Resiliencia | Serve-stale RFC (1,8 s / 30 s / 1 día / 30 s); prefetch del 10 % para TTL ≥ 10 s | Medio | Con la WAN desconectada, los nombres vistos en las últimas 24 h responden en ≤ 2 s con TTL 30. Con prefetch, carga extra ≤ 15 % y menos fallos por expiración en los nombres más consultados |
| 4. Pulido | AAAA y HTTPS locales inmediatos; TTL local diferenciado y SOA corto; snapshot atómico; documentar Unbound como upstream opcional; DoT solo si sigue en Wi-Fi | Bajo-medio | Un AAAA local de un dispositivo sin IPv6 responde en menos de 2 ms; ninguna asignación por consulta en el camino local (benchmark de Go) |

**Ganancias esperadas acumuladas (estimaciones):**

- **Fase 1:** media en Wi-Fi de unos 100 ms a unos 40 ms y cola de 2 s a unos 250 ms.
- **Fase 2:** media de lo reenviado de unos 32 ms a unos 32·(1−H) ms; con H = 0,6, unos 13 ms.
- **Fase 3:** convierte las caídas de la WAN en respuestas en lugar de SERVFAIL.

---

## Lo que no se pudo confirmar

- Tasas de aciertos y volumen por dispositivo en hogares.
- Memoria por entrada de caché.
- Latencia de DoT o DoH con conexión caliente desde redes domésticas en 2024–2026.
- Timeouts de inactividad de Google y Quad9.
- QUIC en la stdlib de Go.
- El tratamiento de FORMERR en dnsproxy y CoreDNS.
- El algoritmo de puertos efímeros del kernel de Raspberry Pi OS.
- El timeout por defecto de la CLI de dnsproxy.
- El artículo original de "The Tail at Scale" (CACM devolvió 403).

RFC 2308, 2181, 8310 y 9250 se citaron sin volver a consultarlas en esta sesión.

## Conclusión

La conclusión de fondo es que el cuello de botella de dns-home no es Go, ni miekg/dns, ni la copia profunda: es la decisión de no recordar nada y de esperar 2 s a un paquete perdido. Las dos correcciones de mayor impacto son también las más baratas en dependencias, porque las dos caben en stdlib.

Hay además un hallazgo que reordena las prioridades: el reenvío actual usa el ID del cliente y no valida la pregunta. **Añadir una caché sin corregir esto antes convertiría un riesgo efímero en uno persistente.** Por eso la fase 1 va antes que la caché, aunque la caché sea la que más milisegundos ahorra.

## Fuentes

Todas consultadas el 2026-12-07, salvo que se indique otra cosa.

- CoreDNS cache README y cache.go (master, dic 2026): https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/README.md · https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/cache.go · https://coredns.io/plugins/cache/
- CoreDNS forward README, forward.go, connect.go, request.go (master; v1.15.0 del 2026-10-21): https://github.com/coredns/coredns/blob/master/plugin/forward/README.md · https://github.com/coredns/coredns/blob/master/plugin/forward/forward.go · https://github.com/coredns/coredns/blob/master/plugin/pkg/proxy/connect.go · https://github.com/coredns/coredns/blob/master/request/request.go
- AdGuard dnsproxy (master; v0.87.1 del 2026-12-07): README, proxy/cache.go, exchange.go, upstream/parallel.go, config.go, pending.go, go.mod: https://github.com/AdguardTeam/dnsproxy
- AdGuard Home config.go (master) y wiki (menciona v0.108.0-b.5): https://raw.githubusercontent.com/AdguardTeam/AdGuardHome/master/internal/home/config.go · https://github.com/AdguardTeam/AdGuardHome/wiki/Configuration
- Blocky (main; v0.38.0 del 2026-12-04): docs "latest" y caching_resolver.go, upstream_resolver.go: https://0xerr0r.github.io/blocky/latest/configuration/ · https://github.com/0xERR0R/blocky/tree/main/resolver
- Unbound docs "latest" (menciona la 1.23.0): unbound.conf, serve-stale, server selection, performance: https://unbound.docs.nlnetlabs.nl/en/latest/
- dnsmasq man page (línea 2.93): https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html; listas de correo 2018/2019 citadas en la sección 3
- Knot Resolver 6.5.1, caché y serve-stale: https://www.knot-resolver.cz/documentation/latest/config-cache.html
- miekg/dns v1.1.74 (2026-12-02) y v2 v0.6.153 (2026-12-02): https://github.com/miekg/dns · https://pkg.go.dev/codeberg.org/miekg/dns
- Librerías de caché (API de GitHub): otter v2.4.0, ristretto v2.4.2, golang-lru v2.0.7, ttlcache v3.4.1, theine-go v0.6.3 (enlaces en la sección 2)
- RFCs: 2308, 2181, 5452, 6891, 7766, 7858, 7871, 8198, 8305, 8484, 8767, 9520 en https://www.rfc-editor.org/
- DNS Flag Day 2020: https://www.dnsflagday.net/2020/
- Böttger et al. 2019, Doan et al. 2021 y Hounsel et al. 2020 (enlaces en la sección 5)
- "The Tail at Scale", resúmenes secundarios: https://blog.acolyer.org/2015/01/15/the-tail-at-scale/ · https://warrenqi.github.io/2020/03/28/tail-at-scale.html
- Pi-hole: guía de Unbound, de benchmark y foros: https://docs.pi-hole.net/guides/dns/unbound/ · https://docs.pi-hole.net/guides/misc/benchmark/
- Herramientas: dnspyre v3.12.0 https://github.com/Tantalor93/dnspyre · flamethrower https://github.com/DNS-OARC/flamethrower · dnsperf 2.16.0 https://www.dns-oarc.net/tools/dnsperf
- Go: GC guide https://go.dev/doc/gc-guide · sync/atomic https://pkg.go.dev/sync/atomic
- Caso de estudio doméstico: https://www.smarthomeperfected.com/pi-hole-vs-adguard-home/
- Código de dns-home: `internal/resolver/resolver.go` (función `forward`), leído el 2026-12-07
