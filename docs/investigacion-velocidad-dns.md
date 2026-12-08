# dns-home: cómo hacer el DNS más rápido y resistente (versión final)

**7 de diciembre de 2026 · Raspberry Pi por Ethernet, 10–40 dispositivos, Go sin CGO, miekg/dns v1, servicio systemd.**

Este documento junta dos investigaciones independientes y se queda con lo mejor de cada una:

- **A**: la investigación hecha en esta sesión, con lectura del código de `internal/resolver/resolver.go`. El original está en `reports/Optimización de velocidad DNS doméstico.md`.
- **B**: `reports/investigacion-dns-home.md`, hecha sin acceso al código y más rigurosa en semántica DNS y metodología.

La sección «Qué tomamos de cada una» explica qué se eligió cuando las dos discrepan. Todas las fuentes se consultaron el 2026-12-07. Las cifras marcadas como *estimación* no vienen de una fuente publicada y hay que medirlas en la Pi.

---

## Resumen ejecutivo

1. **Corregir primero el reenvío, que hoy tiene dos fallos de seguridad.** dns-home reenvía la consulta con el ID que puso el cliente y no comprueba que la pregunta de la respuesta sea la que se hizo. Con caché, una respuesta falsa quedaría guardada. Hay que usar un ID nuevo hacia el upstream, validar la pregunta y anunciar EDNS de 1232 bytes. *(Verificado en el código.)*
2. **Elegir los upstreams por política, no solo por velocidad.** 9.9.9.9 bloquea dominios de amenazas y 8.8.8.8 no. Si se pregunta a los dos a la vez, la misma consulta puede resolverse o bloquearse según cuál conteste antes, y la caché alarga ese resultado. Lo correcto es usar dos direcciones del mismo proveedor: 8.8.8.8 + 8.8.4.4, o 9.9.9.9 + 149.112.112.112. *(Aporte de B.)*
3. **Lanzar el segundo upstream si el primero no contesta en unos 100–150 ms (hedge)**, con un plazo total de 1–1,5 s, en lugar de esperar 2 s por intento. Una pérdida pasa a costar unos 159 ms en lugar de 2 059 ms.
4. **Agregar una caché en memoria y agrupar las consultas idénticas que llegan al mismo tiempo (coalescencia).** Es lo único que hace a dns-home más rápido que preguntar directo al upstream: un acierto cuesta 1 ms en vez de unos 33 ms. Valores para empezar: 2 048 entradas y 4 MiB, TTL positivo de hasta 1 h, negativo de hasta 5 min. Basta la biblioteca estándar.
5. **Después, resiliencia:** responder con datos vencidos si fallan los upstreams (RFC 8767, TTL de salida de 30 s), y renovar antes de tiempo los nombres populares solo si las mediciones lo justifican.
6. **Medir antes y después**, con contadores en memoria visibles en la UI y pruebas desde un equipo con cable. DoT, DoH, DoQ y Unbound no dan velocidad en este caso.

---

## Punto de partida

| Trayecto | Mediana | Máximo | Lectura |
|---|---:|---:|---|
| Pi → 8.8.8.8 (nombres poco consultados) | 31 ms | 83 ms | La mejor mediana |
| Pi → 9.9.9.9 | 59 ms | 67 ms | El máximo más bajo; filtra amenazas |
| Pi → 1.1.1.1 | 99 ms | 191 ms | Sin ventaja desde esta red |
| Reenviador del módem | ~3 000 ms | – | Descartado |
| dns-home hoy, nombres populares | 32–34 ms | – | Igual que ir directo al upstream |

En Wi-Fi se perdía cerca de 1 de cada 30 consultas, y cada pérdida costaba 2 s. Con la Pi en cable desaparecieron los timeouts. Las muestras fueron pequeñas, así que de los máximos no se puede deducir el p99.

**Lo que se verificó en el código (`internal/resolver/resolver.go`):**

- `forward` reenvía el mensaje del cliente tal cual. El ID y las opciones EDNS del cliente llegan al upstream sin cambios.
- Cada intento UDP espera 2 s y cada intento TCP 3 s, con un plazo global de 5 s. Los upstreams se prueban en serie.
- Nadie compara la pregunta de la respuesta con la consulta.
- **Hallazgo nuevo de esta versión:** los NXDOMAIN y las respuestas vacías locales no incluyen un registro SOA. Sin SOA, el cliente no sabe cuánto tiempo guardar la respuesta negativa, y el sistema operativo aplica su propio criterio (ver la sección 9).

**Por qué hoy no hay ganancia:** un reenviador sin caché solo puede igualar al upstream, nunca superarlo. Copiar el estado en cada consulta cuesta microsegundos (*estimación*) y no explica la latencia.

---

## 1. Caché

### Cómo lo hacen los resolvers de referencia

| Referencia | Clave | TTL | Tamaño y expulsión |
|---|---|---|---|
| CoreDNS (cache) | Nombre normalizado, tipo, clase, DO y CD; sin ECS | Mínimo 5 s, máximo 3 600 s; negativo 1 800 s; SERVFAIL 5 s; descuenta el tiempo transcurrido al servir | 9 984 entradas en 256 fragmentos, expulsión aleatoria. La sección `denial` habla de LRU (contradicción). Unos 30 MB con 10 000 entradas llenas en Kubernetes (~3 kB por entrada en ese caso) |
| Blocky | Tipo y nombre; no guarda respuestas con CD | Configurable; NXDOMAIN fijo de 30 min, no calculado del SOA | LRU por fragmentos, sin límite por defecto |
| dnsproxy / AdGuard Home | Tipo, clase y nombre, más DO; caché aparte para ECS | Expiración del mensaje; modo «optimista» propio | Límite en bytes: 64 KiB en dnsproxy, 4 MiB en AdGuard Home |
| Unbound | Mensajes y RRsets por separado | Mínimo 0, máximo 86 400 s, negativo 3 600 s; advierte que subir el mínimo desobedece al dueño de la zona | LRU con presupuesto en bytes; el consumo real es 2–2,5 veces lo configurado |
| dnsmasq | Registros; A, AAAA, CNAME y SRV por defecto | Usa el TTL restante; negativos con SOA | LRU, 150 nombres; unos 128 B por entrada según su autor (2018) |
| Knot Resolver 6.5.1 | RRsets y pruebas negativas | Mínimo 5 s, máximo 1 día | LMDB persistente en disco (escribiría en la SD) |

Fuentes: [CoreDNS cache](https://coredns.io/plugins/cache/) · [cache.go](https://raw.githubusercontent.com/coredns/coredns/master/plugin/cache/cache.go) · [escala CoreDNS](https://github.com/coredns/deployment/blob/master/kubernetes/Scaling_CoreDNS.md) · [Blocky](https://0xerr0r.github.io/blocky/latest/configuration/) · [dnsproxy](https://github.com/AdguardTeam/dnsproxy) · [AdGuard Home config.go](https://raw.githubusercontent.com/AdguardTeam/AdGuardHome/master/internal/home/config.go) · [unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html) · [rendimiento de Unbound](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/performance.html) · [dnsmasq](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html) · [memoria de dnsmasq](https://lists.thekelleys.org.uk/pipermail/dnsmasq-discuss/2018q3/012387.html) · [Knot](https://www.knot-resolver.cz/documentation/latest/config-cache.html)

**El tamaño de caché que necesita una casa no está bien medido.** El único dato publicado es un caso de estudio: unas 580 000 consultas y 7 461 dominios únicos en dos semanas ([smarthomeperfected](https://www.smarthomeperfected.com/pi-hole-vs-adguard-home/)). No hay tasas de aciertos publicadas para reenviadores domésticos.

### Recomendación

**Qué se guarda.** La respuesta completa de un upstream, empaquetada en bytes (como hace dnsproxy) e inmutable, junto con la hora en que se guardó. Así nunca se comparte un mensaje que alguien pueda modificar entre goroutines. Al servirla:

- se arma una respuesta propia para cada cliente, con su ID y su pregunta;
- se descuenta el tiempo transcurrido del TTL de **cada** registro;
- la entrada vence cuando vence su registro de TTL más corto;
- el registro OPT no cuenta para el TTL y nunca se guarda (RFC 6891);
- leer una entrada nunca extiende su vida.

Fuentes: [RFC 2181 §5](https://www.rfc-editor.org/rfc/rfc2181#section-5) · [RFC 6891 §6](https://www.rfc-editor.org/rfc/rfc6891#section-6)

**Clave.** Nombre en minúsculas, tipo, clase y los bits DO y CD. ECS no se usa y no se envía hacia los upstreams. Si una consulta trae opciones que dns-home no maneja, va por un camino sin caché y sin coalescencia. Fuentes: [RFC 4343](https://www.rfc-editor.org/rfc/rfc4343) · [RFC 7871 §7.3](https://www.rfc-editor.org/rfc/rfc7871#section-7.3)

**Cada tipo de resultado tiene su propio reloj:**

| Resultado | Cuánto se guarda |
|---|---|
| Positivo | El TTL recibido, con un tope de **3 600 s** y **sin mínimo artificial**. Una respuesta con TTL 0 se entrega, pero no se guarda. |
| NXDOMAIN con SOA | El menor entre el TTL del SOA y su campo MINIMUM, con un tope de **300 s**. Vale para cualquier tipo de ese nombre. Si una cadena de CNAME termina en NXDOMAIN, se guarda solo para la pregunta exacta. |
| NODATA con SOA (el nombre existe, pero no tiene ese tipo) | La misma regla, pero solo para ese tipo: una AAAA negativa no debe tapar una A válida. |
| Negativo sin SOA | No se guarda. |
| Fallo final (todos los upstreams fallaron) | **2 s** al principio, con espera creciente si el fallo continúa; RFC 9520 exige entre 1 s y 5 min. Nunca reemplaza un positivo todavía válido. Un SERVFAIL de un upstream mientras otro sigue pendiente todavía no es un fallo final. |
| Respuestas truncadas, con más de una pregunta, o que no son consultas normales | No se guardan. |

Fuentes: [RFC 2308](https://www.rfc-editor.org/rfc/rfc2308) · [RFC 8020](https://www.rfc-editor.org/rfc/rfc8020) · [RFC 9520](https://www.rfc-editor.org/rfc/rfc9520.html)

**Tamaño.** Dos límites: **2 048 entradas** y **4 MiB** de claves y datos, contando también las entradas vencidas que se guardan para el punto 4. Hasta 512 de esas entradas pueden ser negativas. Al llegar a cualquiera de los dos límites, se expulsan primero las vencidas fuera de la ventana de datos vencidos y después las menos usadas. El límite en bytes protege de respuestas grandes, que una cuenta de entradas no detecta. Conviene medir con 0, 512 y 2 048 entradas, y duplicar el tamaño solo si se expulsan entradas vigentes que se vuelven a pedir.

**Los nombres locales nunca entran en esta caché.** Se resuelven antes de consultarla, así una edición en la UI se ve en la siguiente consulta a la Pi.

### Ganancia esperada

Con un fallo de caché de unos 33 ms y un acierto de unos 1 ms (*estimación*), el ahorro medio por consulta externa es la tasa de aciertos por 32 ms:

| Tasa de aciertos | Ahorro medio |
|---:|---:|
| 25 % | 8 ms |
| 50 % | 16 ms |
| 75 % | 24 ms |

La tasa real de esta casa hay que medirla. Un caso que la reduce: un cliente que pregunta cada 2 min un nombre con TTL de 60 s falla siempre ([Pi-hole discourse](https://discourse.pi-hole.net/t/poor-dns-cache-utilisation-after-v5-upgrade/33084)).

---

## 2. ¿Librería o biblioteca estándar?

| Opción | A favor | En contra |
|---|---|---|
| **map, `container/list` y mutex (stdlib)** | Sin dependencias; control directo de los dos límites y del TTL | Unos cientos de líneas propias, con sus pruebas |
| hashicorp/golang-lru v2 (MPL-2.0) | LRU estable y segura para uso concurrente | `expirable` tiene un solo TTL para toda la caché; la cuenta en bytes es aparte; última versión de 2023 |
| otter v2.4.0 (Apache-2.0, octubre 2026) | Expiración por entrada, sin dependencias en ejecución | Su ventaja en tasa de aciertos solo cuenta si la caché es menor que el conjunto de nombres activos |
| ristretto v2 | Muy rápida | Puede descartar escrituras sin avisar; 4 dependencias |
| ttlcache v3 | Simple | Extiende la expiración en cada lectura por defecto, lo que es incorrecto para DNS |
| theine | W-TinyLFU | Poco usada; arrastra xxh3 |
| Importar la caché de CoreDNS o de dnsproxy | Código probado | Atada al resto del proyecto; dnsproxy arrastra quic-go, dnscrypt y gonum |

Fuentes: [golang-lru](https://github.com/hashicorp/golang-lru) · [otter](https://github.com/maypok86/otter) · [ristretto](https://github.com/dgraph-io/ristretto) · [ttlcache](https://github.com/jellydator/ttlcache) · [theine](https://github.com/Yiling-J/theine-go) · [go.mod de dnsproxy](https://github.com/AdguardTeam/dnsproxy/blob/master/go.mod)

**Decisión: biblioteca estándar.** Una casa genera, como mucho, decenas de consultas por segundo. Ninguno de los reenviadores de referencia usa estas librerías. Si más adelante hiciera falta una, la única justificable es otter v2.

La coalescencia se hace con un mapa de consultas en curso, o con `golang.org/x/sync/singleflight`, que hoy no está en el go.mod. El campo `SingleInflight` de miekg/dns está obsoleto y no hace nada.

**Sobre miekg/dns:** v1 está en mantenimiento («only specific fixes») y algún día se archivará. v2 está en codeberg.org/miekg/dns, en la versión 0.6.153, y prevé su v1.0 para «2028?». CoreDNS, dnsproxy y Blocky siguen en v1, así que no hay prisa por migrar. Guardar las respuestas como bytes también facilita esa migración futura. Fuentes: [miekg/dns](https://github.com/miekg/dns) · [v2](https://pkg.go.dev/codeberg.org/miekg/dns)

---

## 3. Upstreams

### Primero la política, después la velocidad *(aporte de B)*

9.9.9.9 bloquea dominios de amenazas y 8.8.8.8 no ([Quad9](https://docs.quad9.net/services/) · [Google](https://developers.google.com/speed/public-dns/faq)). Si se pregunta a los dos a la vez y se usa la primera respuesta, la misma consulta puede resolverse o bloquearse según cuál conteste antes, y la caché alarga ese resultado. Hay que elegir una sola política:

- **Velocidad (Google):** 8.8.8.8 y 8.8.4.4. 8.8.4.4 no se midió todavía.
- **Filtrado (Quad9):** 9.9.9.9 y 149.112.112.112.

Dos direcciones del mismo proveedor pueden fallar a la vez. Si se quieren dos proveedores distintos, hay que aceptar por escrito que sus respuestas pueden diferir. El módem queda siempre fuera.

> La configuración actual (`8.8.8.8, 9.9.9.9`) mezcla las dos políticas. Hoy no importa porque se usan en serie, pero hay que corregirlo antes de introducir el hedge.

### Cómo lo hacen otros

- **Carrera entre upstreams:**
  - dnsproxy `parallel` usa la primera respuesta que no sea SERVFAIL, y cuenta NXDOMAIN y REFUSED como éxito.
  - Blocky `parallel_best`, su modo por defecto, elige 2 upstreams y usa al más rápido.
  - dnsmasq lo hace con `--all-servers`.
- **Conmutación por timeout:** CoreDNS (2 s de lectura), Blocky `strict` y dnsmasq por defecto. En todos, el timeout de cada intento es el tiempo que el usuario se queda esperando.
- **Elección según historial:**
  - Unbound guarda el RTT de cada servidor durante 15 min, elige dentro de una banda de 400 ms y asume 376 ms para un servidor desconocido.
  - dnsproxy `load_balance` usa un promedio que nunca olvida, y le cuesta recuperarse tras un mal momento ([issue #536](https://github.com/AdguardTeam/dnsproxy/issues/536)).
  - dnsmasq vuelve a poner a competir a todos los servidores cada 50 consultas o cada 20 s (según una fuente de 2018, cada 10 s).
- **Hedging:** según «The Tail at Scale», en BigTable un hedge a los 10 ms bajó la cola de 1 800 ms a 74 ms con un 2 % más de peticiones. Los resúmenes no coinciden en si era el p99 o el p99.9, y el artículo original no se pudo leer. **No hay estudios de hedging específicos para DNS.**

Fuentes: [dnsproxy parallel.go](https://raw.githubusercontent.com/AdguardTeam/dnsproxy/master/upstream/parallel.go) · [CoreDNS forward](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md) · [selección de servidor en Unbound](https://unbound.docs.nlnetlabs.nl/en/latest/reference/history/info-timeout-server-selection.html) · [dnsmasq 2019](https://lists.thekelleys.org.uk/pipermail/dnsmasq-discuss/2019q4/013616.html) · [Tail at Scale (resumen)](https://blog.acolyer.org/2015/01/15/the-tail-at-scale/)

| Estrategia | Envíos por fallo de caché | Cola ante una pérdida | Riesgo |
|---|---|---|---|
| Serie con 2 s (hoy) | 1 | ~2 059 ms | Cada pérdida cuesta 2 s |
| Paralelo inmediato | 2 | ~59 ms | Duplica el tráfico; con políticas distintas, resultados al azar |
| **Hedge a unos 100–150 ms** | ~1,05 (*estimación*) | ~159 ms | Mínimo, con un umbral razonable |
| Según historial + hedge | ~1 + sondeos | Igual que el hedge | Oscila si no hay margen de estabilidad |

### Recomendación

**Hedge con dos upstreams de la misma política.**

- **Primer intento:** al upstream con mejor latencia medida. Al principio, el de menor mediana. Después, el de mejor media móvil (peso de 1/8 para cada medición nueva), cambiando de orden solo si el otro es al menos un 20 % o 10 ms mejor.
- **Segundo intento:** si el primero no contestó en **100 ms**, o antes si da un error de red o responde SERVFAIL. Más adelante, el umbral puede ser 3 veces la media del primario, acotado entre 50 y 300 ms.
- **Plazos:** **600 ms** por intento UDP, y un plazo total de **1 s**, compartido con el reintento por TCP. Hay que ampliarlo a **1,5 s** si las mediciones muestran respuestas válidas que llegan tarde: un upstream que resuelve un nombre poco consultado puede tardar más que nuestras muestras.
- **Qué respuesta gana:**
  - NOERROR (también la vacía) y NXDOMAIN se devuelven al instante.
  - Una respuesta truncada pasa a TCP; la incompleta nunca gana.
  - Un SERVFAIL deja que siga el otro intento.
  - Un REFUSED activa el otro upstream. Si ambos dicen REFUSED, se devuelve REFUSED, porque es una decisión de política.
  - FORMERR no se devuelve mientras otro upstream pueda responder (*inferencia*).
  - Al terminar, se cancela lo que sobre.
- **Caída continua:** tras varios fallos seguidos, una pausa de 5–30 s con una sonda de recuperación. Los nombres locales siguen respondiendo siempre.
- **Mantener el umbral de 100 ms** solo si, en una semana normal, los envíos duplicados quedan por debajo del 5 % y el p99 de los fallos de caché mejora.

**Ganancia esperada (*estimación*):** con una pérdida del primario y un secundario de 59 ms, la consulta pasa de 2 059 ms a unos 159 ms. Con 1 pérdida cada 30, eso son unos 63 ms ahorrados por fallo de caché en promedio. Con cable y sin pérdidas, la mediana casi no cambia: el hedge sirve para la cola, no para la mediana.

---

## 4. Datos vencidos y renovación anticipada

| Fuente | Cuánto tiempo sirve vencidos | TTL de salida | Cuándo |
|---|---|---|---|
| RFC 8767 | 1–3 días | 30 s (debe ser mayor que 0) | Tras 1,8 s sin respuesta; reintenta como mucho cada 30 s |
| Unbound (desde 1.23.0) | 1 día | 30 s | Modo RFC, que llama «the safer default» |
| CoreDNS | 1 h | 0 en coredns.io (contradice la RFC) | Inmediato o verificando primero |
| dnsproxy (modo optimista) | 12 h | 30 s (la wiki de AdGuard dice 10 s) | Inmediato |
| dnsmasq y Knot | 1 día | – | Tras un fallo |

Riesgos que enumera la RFC: firmas DNSSEC vencidas, registros que su dueño ya retiró, certificados emitidos hacia direcciones viejas y cadenas de CNAME que mezclan datos viejos y nuevos. Fuentes: [RFC 8767](https://www.rfc-editor.org/rfc/rfc8767.html) · [Unbound serve-stale](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/serve-stale.html) · [CoreDNS](https://coredns.io/plugins/cache/)

### Recomendación

**Servir vencidos solo cuando falla la resolución, nunca en modo optimista.**

- **Cuándo:** cuando la resolución fresca falló o se agotó el plazo total de 1–1,5 s. Esto queda dentro de los 1,8 s de la RFC.
- **Qué entra:** respuestas positivas A, AAAA y HTTPS ya servidas antes, con sus cadenas de CNAME.
- **Qué no entra:** negativos, nombres locales, respuestas bloqueadas por política y respuestas DNSSEC cuya validez no se pueda comprobar. dns-home nunca pone el bit AD por su cuenta.
- **TTL de salida:** **30 s**, y nunca más que el TTL original.
- **Cuánto tiempo:** **hasta 6 h** después de vencer, como punto medio. B propone 1 h y la RFC 1–3 días. Si los cortes de internet de la casa suelen durar más, subirlo a 1 día. Un refresco fallido no extiende ese plazo.
- **Reintentos:** como mucho una vez cada **30 s** por nombre durante la caída. Cualquier respuesta fresca válida, incluso un NXDOMAIN, reemplaza al dato viejo.
- **Aviso al cliente:** opcional, con el código EDE «Stale Answer» para clientes EDNS ([RFC 8914](https://www.rfc-editor.org/rfc/rfc8914)).

**Renovación anticipada (prefetch): opcional y a prueba.**

- Solo para entradas con al menos **5 consultas** recientes, sin pausas de más de 1 min entre ellas, y con un TTL de al menos 10 s.
- Se dispara con un acierto en el **último 10 %** del TTL.
- Una renovación por nombre y **2 en total** a la vez; las consultas de usuarios tienen prioridad.
- Los negativos no se renuevan.
- Mantenerlo solo si reduce al menos un 20 % los fallos por vencimiento con no más de un 10 % de envíos extra. Unbound calcula que agrega un 10 % de tráfico.

**Ganancia:** servir vencidos no ahorra milisegundos; cambia SERVFAIL por respuestas útiles durante un corte. El prefetch ahorra unos 32 ms en cada fallo por vencimiento que evita, pero no hay datos publicados sobre cuántos fallos evita en una casa.

---

## 5. Transporte hacia el upstream

| Opción | Latencia en un fallo de caché (*modelo de n RTT*) | Comentario |
|---|---|---|
| **UDP, con TCP si llega truncada** | ≈1 RTT (~31 ms) | El más rápido; las pérdidas las cubre el hedge |
| TCP persistente | ≈1 RTT en caliente, ≈2 en frío | Solo si las truncadas pesan en el p95 |
| DoT persistente (TLS 1.3) | ≈1 RTT en caliente, ≈3 en frío | Autentica y cifra; miekg/dns lo soporta |
| DoH con HTTP/2 | Similar a DoT, más la capa HTTP | Posible con `net/http`; unas 4 veces más bytes con conexión persistente |
| DoQ | Sin datos para este caso | Requiere quic-go |

**Mediciones publicadas:**

- **Lu et al., IMC 2019:** con conexiones reutilizadas, DoT costó **+9 ms** y DoH **+6 ms** de mediana frente al DNS normal. Sin reutilizarlas, **+77 ms** y **+89 ms** frente a DNS sobre TCP, en EE. UU. ([PDF](https://chaoyi.lu/paper/imc19-doe.pdf))
- **Böttger et al., IMC 2019:** DoH usa unas 30 veces los bytes de UDP, o unas 4 con conexión persistente ([arXiv](https://arxiv.org/abs/1909.06192)).
- **Doan et al., PAM 2021:** DoT sin reutilizar la conexión fue entre 100 ms y 1 s más lento ([PDF](https://home.cit.tum.de/~doan/2021-pam-paper.pdf)).
- **Hounsel et al., WWW 2020:** el resultado depende de la red y del proveedor; en redes muy malas, DoH llegó a ser hasta 1 s más lento ([arXiv](https://arxiv.org/abs/1907.08089)).

Estos estudios no coinciden en cómo se comporta DoT con pérdidas; la diferencia se explica sobre todo por si reutilizan la conexión o no. No se encontraron mediciones de 2024–2026 con conexiones calientes.

**Recomendación:** UDP con hedge, abriendo un socket nuevo por consulta para mantener aleatorio el puerto de origen, y TCP solo cuando llega una respuesta truncada. DoT solo si se quiere privacidad o si el proveedor intercepta el puerto 53. En ese caso, 1 o 2 conexiones persistentes por upstream, con 30–60 s de inactividad antes de cerrarlas. En velocidad no se gana nada.

---

## 6. Coalescencia, concurrencia y seguridad

**Validar cada respuesta (obligatorio antes de la caché):**

- Un **ID nuevo e impredecible** hacia el upstream, independiente del ID del cliente, que se restaura al responder. Así lo hace CoreDNS.
- Un socket UDP nuevo por intento, para que el puerto de origen sea aleatorio.
- Comprobar el ID, el bit QR, el opcode y la pregunta completa: nombre (sin distinguir mayúsculas), tipo y clase. miekg/dns comprueba el ID, pero **no la pregunta**.
- Si no coincide, descartar la respuesta sin tocar la caché y sin castigar al upstream.
- No convertir registros adicionales en respuestas a otras preguntas.
- Limitar el puerto DNS a la red local.
- 0x20 (mayúsculas aleatorias en el nombre) no se usa: ni CoreDNS ni Blocky lo usan.

Fuentes: [RFC 5452](https://www.rfc-editor.org/rfc/rfc5452) · [RFC 2181 §5.4.1](https://www.rfc-editor.org/rfc/rfc2181#section-5.4.1) · [CoreDNS connect.go](https://github.com/coredns/coredns/blob/master/plugin/pkg/proxy/connect.go) · [miekg/dns client.go](https://github.com/miekg/dns/blob/master/client.go)

**Coalescencia:**

- La clave es la misma que la de la caché, y solo se comparte el resultado.
- Cada cliente recibe su propia copia, con su ID, su pregunta y su tamaño UDP.
- La resolución compartida tiene su propio plazo y no se cancela si se va el primer cliente.
- Todos los clientes en espera reciben el código de respuesta original, también NXDOMAIN y SERVFAIL. dnsproxy tuvo justo este error ([issue #535](https://github.com/AdguardTeam/dnsproxy/issues/535)).
- Con 20 consultas idénticas a la vez, sale 1 sola hacia el upstream.

**Límites de concurrencia:**

- 32 resoluciones externas distintas a la vez;
- 64 intentos hacia los upstreams, contando los del hedge;
- 32 clientes esperando la misma consulta;
- 256 peticiones externas pendientes en total.

Si se llenan, se responde desde la caché si hay algo válido, o con REFUSED sin guardarlo. Los nombres locales y los aciertos de caché siguen respondiendo siempre. Como referencia, CoreDNS tiene `max_concurrent`, desactivado por defecto, y estima unos 2 KiB por consulta en curso.

**EDNS y truncado:**

- Hacia el upstream se anuncian **1 232 bytes** (DNS Flag Day 2020) y se conservan DO y CD. No se reenvían cookies, padding ni ECS del cliente.
- El registro OPT se arma de nuevo en cada salto. Hacia un cliente sin EDNS, el límite es de 512 bytes.
- Una respuesta truncada se repite por TCP y solo se guarda la completa.
- Al servir desde caché a un cliente con un búfer pequeño, se trunca por conjuntos de registros enteros y se marca TC.

Blocky usa 1 232 fijo y CoreDNS copia el tamaño del cliente. Para una caché compartida es mejor el enfoque de Blocky. Fuentes: [DNS Flag Day 2020](https://www.dnsflagday.net/2020/) · [RFC 6891](https://www.rfc-editor.org/rfc/rfc6891) · [RFC 9715](https://www.rfc-editor.org/rfc/rfc9715) · [RFC 7766](https://www.rfc-editor.org/rfc/rfc7766)

---

## 7. Medición

### Contadores en memoria, visibles en la UI (sin Prometheus y sin escribir en la SD)

- **Consultas por resultado:** local, NXDOMAIN local, acierto fresco (positivo o negativo), dato vencido servido, coalescida, reenviada, SERVFAIL final y REFUSED por sobrecarga.
- **Por upstream:** intentos, respuestas, timeouts, cancelaciones, truncadas, reintentos por TCP, códigos de respuesta, hedges enviados y ganados.
- **Latencia por upstream:** en rangos de 0,25, 0,5, 1, 2, 5, 10, 25, 50, 75, 100, 150, 250, 500, 1 000, 2 000 y 4 000 ms o más.
- **Caché:** entradas, bytes y expulsiones. Además, tiempo de actividad, renovaciones anticipadas, rechazos por límite y la concurrencia máxima alcanzada.
- **Tasa de aciertos** = aciertos frescos / consultas externas que podían cachearse. Las resueltas por coalescencia o con datos vencidos se cuentan aparte.
- **Multiplicación de tráfico** = envíos a los upstreams / resoluciones externas distintas.
- Sin nombres ni IPs de clientes en logs por consulta.

### Herramientas

- **dnspyre** v3.12.0: UDP, TCP, DoT, DoH, listas ponderadas e histogramas.
- **flamethrower**, ahora en DNS-OARC.
- **dnsperf y resperf** 2.16.0: sirven para buscar el punto de saturación, algo que en una casa sobra.
- **dig**, para comprobar banderas, TTL y SOA de casos concretos.

Fuentes: [dnspyre](https://github.com/Tantalor93/dnspyre) · [flamethrower](https://github.com/DNS-OARC/flamethrower) · [dnsperf](https://www.dns-oarc.org/tools/dnsperf) · [expvar](https://pkg.go.dev/expvar) · [runtime/metrics](https://pkg.go.dev/runtime/metrics)

### Metodología

1. **Preparación:** el equipo que genera las consultas y la Pi, los dos con cable. Anotar la versión, el modelo de Pi, si el sistema es de 32 o 64 bits, los upstreams y la hora. Hacer 3 corridas por escenario, alternando las versiones que se comparan.
2. **Separar poblaciones:** nombres locales, caché caliente, caché vacía con nombres populares, y una mezcla doméstica real.
   > **Ojo con los nombres inventados** (`pruebaN.com`, como los que usamos en el diagnóstico): el upstream no los tiene en caché, así que mide su propia resolución, no a dns-home. Para atribuir el costo a dns-home, usar un upstream controlado con retardos conocidos.
3. **Carga:** 1, 10 y 50 consultas por segundo, una ráfaga de 20 consultas iguales y otra de 20 distintas. Al menos 10 000 consultas por variante para comparar el p99. Una semana de uso normal con los contadores encendidos.
4. **Escenarios de falla:** el primario sano; con un 3 % de pérdida solo en el primario (`tc netem`); con el primario caído; y con internet cortado. Medir latencia, duplicados, datos vencidos servidos y cuánto tarda en volver a datos frescos.
5. **Recursos:** RSS y heap con la caché vacía, llena y después de varias rondas de expulsión.
6. **Siempre percentiles (p50, p95 y p99) y errores, nunca medias.** Un timeout que no se cuenta como respuesta hace que el p99 parezca mejor de lo que es.

---

## 8. ¿Un resolver externo detrás de dns-home?

| Opción | A favor | En contra |
|---|---|---|
| **Caché dentro de dns-home** | Sigue siendo un solo binario; métricas propias | Hay que escribir la semántica DNS |
| Unbound en modo forward, en 127.0.0.1:5335 | Caché, datos vencidos y prefetch ya probados; DNSSEC | Un segundo servicio; unos 12–15 MiB con 2 MiB + 4 MiB de caché (regla de NLnet Labs) |
| Unbound recursivo | Privacidad, sin depender de un proveedor público | Las primeras consultas tardan de cientos de ms a más de 1 s; problemas con CG-NAT |
| dnsmasq | Muy liviano | 150 nombres por defecto; choca con el puerto 53 |
| CoreDNS o Knot | Maduros | Otro binario; Knot escribe la caché en disco |

Fuentes: [guía de Unbound en Pi-hole](https://docs.pi-hole.net/guides/dns/unbound/) · [rendimiento de Unbound](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/performance.html)

**Recomendación:** no incluirlo en el producto. Sí vale la pena usarlo como **control experimental**: Unbound en modo forward, solo en loopback, con los mismos upstreams y una caché de tamaño parecido, sirve para comparar el p95 en caliente, el RSS y los fallos contra la caché propia. Si se instala, debe escuchar solo en 127.0.0.1:5335 por UDP y TCP. Además hay que evitar bucles: que no use la Pi como su propio upstream y que dnsmasq no lea un `resolv.conf` que apunte a dns-home. El puerto 5353 tampoco sirve, porque es de mDNS. Unbound solo compensa de verdad si se quieren resolución recursiva o validación DNSSEC.

---

## 9. Mejoras locales

**SOA en las respuestas negativas locales** *(hallazgo nuevo)*. Hoy los NXDOMAIN y las respuestas vacías locales no llevan SOA, y sin él cada sistema operativo aplica su propia regla: Windows guarda los negativos 300 o 900 s, según la fuente. Agregar un SOA del dominio local con un MINIMUM de **5 s**. Así, un dispositivo recién dado de alta resuelve casi enseguida, y los clientes que respetan la RFC pueden guardar el negativo brevemente.

**AAAA y HTTPS de nombres locales.** Los clientes piden AAAA y A casi a la vez y esperan la AAAA unos 50 ms ([RFC 8305](https://www.rfc-editor.org/rfc/rfc8305)). dns-home ya responde al instante con NOERROR vacío. Hay que mantenerlo así, agregar el SOA y no responder NXDOMAIN a un nombre que existe pero no tiene ese tipo.

**TTL local.** Los cambios en la UI se ven al instante en la Pi, pero no en los clientes que ya guardaron la respuesta.

| Tipo de nombre | TTL | Motivo |
|---|---|---|
| Dispositivo por MAC | 60 s, como hoy | Su IP puede cambiar |
| Dispositivo con IP fija | Hasta 300 s | Su IP no cambia sola. Con 300 s en lugar de 60 s, un cliente consulta hasta ~80 % menos |
| Servicio web (resuelve a la Pi) | Hasta 300 s | La respuesta DNS es la IP de la Pi, que no cambia. Si cambia el puerto o la IP del dispositivo, el proxy lo toma en la siguiente conexión |
| Nombre local inexistente | SOA MINIMUM de 5 s | Que las altas se vean pronto |

**Estado atómico en lugar de copiarlo en cada consulta.** Ahorra microsegundos (*estimación*). Solo vale la pena si un perfil de CPU o de asignaciones lo muestra. Si se hace, el nuevo estado se publica antes de confirmar el guardado al usuario, y una actualización de ARP vieja no puede pisar una edición nueva ([sync/atomic](https://pkg.go.dev/sync/atomic#example-Value-ReadMostly)).

**No vale la pena a esta escala:**

- `SO_REUSEPORT` o varios listeners, salvo que se midan descartes del kernel;
- un búfer UDP más grande, solo si suben los `RcvbufErrors`;
- ajustar GOGC. Un GOMEMLIMIT de 64–128 MB es inofensivo;
- ECS: RFC 7871 lo recomienda apagado;
- agrupar A y AAAA en una sola consulta: RFC 9619 lo prohíbe;
- bloqueo de anuncios: acelera la navegación, pero cambia el alcance del producto.

**Dominio.** `home.arpa` está reservado para redes domésticas ([RFC 8375](https://www.rfc-editor.org/rfc/rfc8375)) y los navegadores lo reconocen como dominio. Hoy se usa `home` por decisión del operador; cambiarlo es opcional.

---

## Plan por fases

Las metas son objetivos de ingeniería propuestos, no resultados. Siempre se comparan con la misma traza y la misma política de upstreams.

| Fase | Contenido | Esfuerzo | Criterio de aceptación |
|---|---|---|---|
| **0. Línea base** | Contadores en la UI; elegir la política (8.8.8.8 + 8.8.4.4, o Quad9 + 149.112.112.112) y medir el segundo upstream; una semana de datos | Bajo | p50, p95, p99, errores y proporción de consultas locales y externas registrados; contadores que cuadran con las consultas enviadas |
| **1. Reenvío correcto y hedge** | ID nuevo y restaurado; validación de la pregunta; EDNS 1232 y OPT por cliente; hedge a 100 ms; 600 ms por intento y 1 s de plazo total (ampliable a 1,5 s); reglas de qué respuesta gana; límites de concurrencia | Medio | Con un 3 % de pérdida en el primario: p95 de las consultas afectadas < 250 ms y ninguna por encima del plazo total. Sin pérdidas: < 5 % de envíos duplicados. Con los dos upstreams caídos: el 100 % de los nombres locales responde bien |
| **2. Caché y coalescencia** | Caché de 2 048 entradas y 4 MiB; TTL positivo hasta 3 600 s y sin mínimo; negativos con SOA hasta 300 s; fallos 2 s con espera creciente; coalescencia | Medio | 20 consultas idénticas a la vez generan 1 envío. Una segunda consulta fresca genera 0 envíos. El TTL baja correctamente y el TTL 0 no se reutiliza. Un AAAA negativo no tapa una A. Nunca se guarda una truncada. Nunca se pasan los límites tras 5 rondas de expulsión. p95 de un acierto ≤ 2 ms en la red con cable. Las ediciones de la UI se ven en la siguiente consulta a la Pi |
| **3. Resiliencia** | Datos vencidos al fallar la resolución (TTL 30 s, hasta 6 h, reintento cada 30 s); SOA en los negativos locales | Medio | Con internet cortado, el 100 % de los nombres positivos ya consultados responde en ≤ 1,5 s con TTL 30. Nunca se sirven negativos, nombres locales ni entradas con más de 6 h vencidas. Al volver internet, el primer refresco reemplaza el dato viejo |
| **4. Prefetch (piloto)** | Prefetch del 10 % en nombres populares | Bajo-medio | Se mantiene solo si reduce ≥ 20 % los fallos por vencimiento con ≤ 10 % de envíos extra |
| **5. Ajustes según mediciones** | TTL local diferenciado; estado atómico; TCP persistente o búfer UDP solo si se mide un problema | Variable | Cada cambio tiene que mejorar una métrica sin empeorar las ediciones simultáneas |
| **Control (en paralelo)** | Unbound en modo forward en loopback, con los mismos upstreams | Bajo | Diferencia de p95 en caliente, RSS y fallos frente a la fase 2 |

**Ganancias acumuladas (*estimación*):**

- **Fase 1:** la cola por pérdidas baja de unos 2 s a menos de 250 ms.
- **Fase 2:** la media de lo reenviado baja a unos 33 × (1 − H) ms, donde H es la tasa de aciertos. Con H = 0,5, unos 17 ms.
- **Fase 3:** un corte de internet deja de ser SERVFAIL para los nombres conocidos.

**Criterio común a todas las fases:** los nombres locales generan **cero** consultas a los upstreams, incluso si el nombre no existe o si los upstreams están caídos. Después de dar de alta, editar o borrar un dispositivo en la UI, la primera consulta directa a la Pi ya muestra el cambio.

---

## Qué tomamos de cada una

| Tema | A (esta sesión) | B | Versión final y por qué |
|---|---|---|---|
| Fallos del código actual | Verificados: ID del cliente, sin validar la pregunta, 2 s/3 s/5 s | Sin acceso al código | **A**, y además el SOA que falta en los negativos locales |
| Política de upstreams | No lo vio | Google y Quad9 filtran distinto, así que no se deben mezclar | **B**: es un riesgo real con la configuración actual |
| Tamaño de la caché | 10 000 entradas | 2 048 entradas + 4 MiB | **B**: el límite en bytes protege de respuestas grandes; el tamaño se ajusta midiendo |
| TTL mínimo | 5 s, como CoreDNS | 0 | **B**: no contradice al dueño de la zona, como advierte Unbound |
| Tope negativo | 1 800 s | 300 s | **B**: las altas y los nombres corregidos se ven antes |
| SERVFAIL | 5 s | 2 s con espera creciente | **B**, dentro del rango de RFC 9520 |
| Hedge | 3× la media del primario (50–300 ms); reenvío a 500 ms; plazo 1,5 s | 100 ms; 600 ms por intento; plazo 1 s | **B** para empezar, con el plazo ampliable a 1,5 s y el umbral adaptativo de A como mejora posterior |
| REFUSED | Dispara el hedge | Distingue una prohibición de política de un fallo | **B** |
| Datos vencidos | Modo RFC: 1,8 s, 1 día | Hasta 250 ms de espera, 1 h | **Intermedio**: al fallar la resolución (≤ 1,5 s), hasta 6 h, ajustable |
| Librería | stdlib; otter como alternativa | golang-lru, o stdlib | **A**: golang-lru `expirable` tiene un solo TTL y no sirve |
| miekg/dns v2 | Estado de v1 y v2 | No lo cubre | **A** |
| Transporte | Böttger, Doan, Hounsel | Lu et al. con cifras de conexión reutilizada | **Ambas** |
| Concurrencia | Un límite de 256 | Cuatro límites (32/64/32/256) | **B** |
| Medición | dnspyre, netem, concurrencia 4 | Rangos de latencia, denominadores, poblaciones, upstream controlado | **B** como base, con las herramientas de A |
| Unbound | No incluirlo | Usarlo como control experimental | **Ambas**: no va en el producto, pero sirve para comparar |
| TTL local | 60, 300 s y SOA de 10–30 s | 300 s para servicios; negativos de 0–5 s; NODATA frente a NXDOMAIN | **Ambas**, con SOA de 5 s |

---

## Lo que no se pudo confirmar

- La tasa de aciertos y el volumen de consultas por dispositivo en una casa.
- La memoria real por entrada en Go sobre ARM, y el RSS de Unbound en una Pi.
- La latencia de DoT o DoH con conexión caliente medida en 2024–2026, y el tiempo de inactividad que toleran Google y Quad9.
- La latencia de 8.8.4.4 y 149.112.112.112 desde esta red.
- Cómo tratan dnsproxy y CoreDNS un FORMERR, y el timeout por defecto de la CLI de dnsproxy.
- El artículo original de «The Tail at Scale» (devolvió 403).
- El algoritmo de puertos efímeros del kernel de Raspberry Pi OS.
- Si Go 1.26 trae QUIC en la biblioteca estándar.

**Contradicciones entre fuentes:**

- El tipo de expulsión negativa en CoreDNS (LRU o aleatoria).
- El TTL de los datos vencidos en CoreDNS (0 frente a los 30 s de la RFC).
- El TTL del modo optimista de AdGuard (10 o 30 s).
- La ventana de prefetch de Blocky («2h» o «120»).
- El intervalo de reevaluación de dnsmasq (10 o 20 s).
- Si Android respeta el TTL.
- Cuánto tiempo guarda Windows las respuestas negativas (300 o 900 s).
- El percentil de «The Tail at Scale».

---

## Fuentes principales

Consultadas el 2026-12-07.

- **RFC:** [1035](https://www.rfc-editor.org/rfc/rfc1035) · [2181](https://www.rfc-editor.org/rfc/rfc2181) · [2308](https://www.rfc-editor.org/rfc/rfc2308) · [4035](https://www.rfc-editor.org/rfc/rfc4035) · [4343](https://www.rfc-editor.org/rfc/rfc4343) · [5452](https://www.rfc-editor.org/rfc/rfc5452) · [6891](https://www.rfc-editor.org/rfc/rfc6891) · [7766](https://www.rfc-editor.org/rfc/rfc7766) · [7858](https://www.rfc-editor.org/rfc/rfc7858) · [7871](https://www.rfc-editor.org/rfc/rfc7871) · [8020](https://www.rfc-editor.org/rfc/rfc8020) · [8198](https://www.rfc-editor.org/rfc/rfc8198) · [8305](https://www.rfc-editor.org/rfc/rfc8305) · [8375](https://www.rfc-editor.org/rfc/rfc8375) · [8484](https://www.rfc-editor.org/rfc/rfc8484) · [8767](https://www.rfc-editor.org/rfc/rfc8767.html) · [8914](https://www.rfc-editor.org/rfc/rfc8914) · [9520](https://www.rfc-editor.org/rfc/rfc9520.html) · [9619](https://www.rfc-editor.org/rfc/rfc9619) · [9715](https://www.rfc-editor.org/rfc/rfc9715)
- **CoreDNS** (1.14.7, 1.15.0, master): [cache](https://coredns.io/plugins/cache/) · [forward](https://github.com/coredns/coredns/blob/master/plugin/forward/README.md) · [escala](https://github.com/coredns/deployment/blob/master/kubernetes/Scaling_CoreDNS.md)
- **dnsproxy** (v0.82.1 a v0.87.1) y **AdGuard Home**: [dnsproxy](https://github.com/AdguardTeam/dnsproxy) · [#535](https://github.com/AdguardTeam/dnsproxy/issues/535) · [#536](https://github.com/AdguardTeam/dnsproxy/issues/536) · [wiki de AdGuard Home](https://github.com/AdguardTeam/AdGuardHome/wiki/Configuration)
- **Blocky** v0.38.0: [configuración](https://0xerr0r.github.io/blocky/latest/configuration/)
- **Unbound** (desde 1.23.0): [unbound.conf](https://unbound.docs.nlnetlabs.nl/en/latest/manpages/unbound.conf.html) · [serve-stale](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/serve-stale.html) · [rendimiento](https://unbound.docs.nlnetlabs.nl/en/latest/topics/core/performance.html)
- **dnsmasq** 2.93: [manual](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)
- **Knot Resolver** 6.5.1: [caché](https://www.knot-resolver.cz/documentation/latest/config-cache.html)
- **Proveedores:** [Google Public DNS](https://developers.google.com/speed/public-dns/faq) · [Quad9](https://docs.quad9.net/services/)
- **Go:** [miekg/dns](https://github.com/miekg/dns) v1.1.74 · [v2](https://pkg.go.dev/codeberg.org/miekg/dns) · [singleflight](https://pkg.go.dev/golang.org/x/sync/singleflight) · [sync/atomic](https://pkg.go.dev/sync/atomic) · [guía del GC](https://go.dev/doc/gc-guide) · [otter](https://github.com/maypok86/otter) · [golang-lru](https://github.com/hashicorp/golang-lru) · [ristretto](https://github.com/dgraph-io/ristretto)
- **Estudios:** [Lu et al. 2019](https://chaoyi.lu/paper/imc19-doe.pdf) · [Böttger et al. 2019](https://arxiv.org/abs/1909.06192) · [Doan et al. 2021](https://home.cit.tum.de/~doan/2021-pam-paper.pdf) · [Hounsel et al. 2020](https://arxiv.org/abs/1907.08089) · [Tail at Scale (resumen)](https://blog.acolyer.org/2015/01/15/the-tail-at-scale/)
- **Herramientas:** [dnspyre](https://github.com/Tantalor93/dnspyre) · [flamethrower](https://github.com/DNS-OARC/flamethrower) · [dnsperf](https://www.dns-oarc.org/tools/dnsperf) · [Pi-hole y Unbound](https://docs.pi-hole.net/guides/dns/unbound/)
- **Código de dns-home:** `internal/resolver/resolver.go` (`forward`, `answerLocal`, `reply`), leído el 2026-12-07.
