# Optimización de velocidad de dns-home

Estrategia para que las consultas DNS que pasan por dns-home sean tan rápidas como sea posible, y para que un upstream lento o caído no se note en la red.

## 1. Punto de partida (mediciones del 2026-12-07)

| Prueba | Antes | Después de los ajustes de red |
|---|---|---|
| Consulta nueva vía dns-home (Endeavour, peor de 30) | 2193 ms (timeout) | 92 ms |
| Consulta vía dns-home (Mac, `example.com`) | 139 ms | 32–34 ms |
| `8.8.8.8` directo desde la Pi (mediana / máx.) | – | 31 / 83 ms |
| `9.9.9.9` directo desde la Pi | – | 59 / 67 ms |
| `1.1.1.1` directo desde la Pi | – | 99 / 191 ms |
| Módem `192.168.0.1` desde la Pi | – | 2931 / 2987 ms |

Lo que ya se hizo, sin tocar código:

1. **La Pi pasó de Wi-Fi a cable.** Por Wi-Fi perdía cerca de 1 de cada 30 paquetes, y cada pérdida costaba 2 s.
2. **Los upstreams pasaron de `1.1.1.1, 8.8.8.8` a `8.8.8.8, 9.9.9.9`**, que son los más rápidos desde esta red.
3. **El módem quedó fuera como DNS.** Su reenviador tarda unos 3 s en nombres que no tiene en caché.

Hoy dns-home tarda casi lo mismo que preguntar directo a `8.8.8.8`. Lo que falta es que **no aporta nada propio a la velocidad**: no tiene caché y no se protege de un upstream lento.

## 2. Cómo funciona hoy (`internal/resolver/resolver.go`)

- **Sin caché.** Cada consulta que no es local sale a internet, aunque otro dispositivo haya preguntado lo mismo un segundo antes. Cada cliente tiene su propia caché, pero no la comparte con los demás.
- **Upstreams en serie** (`forward`). Se prueba el primero y, si no contesta en 2 s (`udpTimeout`), el siguiente. Un paquete perdido equivale a 2 s de espera para quien navega.
- **Si fallan todos, responde SERVFAIL.** No hay respuesta de reserva con datos guardados.
- **`Snapshot()` en cada consulta.** Copia todo el estado: dispositivos, servicios y upstreams. Con decenas de dispositivos es barato, pero se hace en cada consulta, incluso en las que se reenvían.
- **`ownAddr` en cada consulta** a un servicio web. Abre un socket UDP para saber qué dirección propia responder. Es barato, pero innecesario si se repite.
- **TTL local fijo de 60 s** (`localTTL`). Los clientes vuelven a preguntar cada minuto por los nombres `.home`, aunque la IP de un dispositivo con IP fija nunca cambie.

## 3. Mejoras propuestas

Ordenadas por impacto/esfuerzo. Las dos primeras dan casi todo el beneficio.

### 3.1 Consultar los upstreams en paralelo (prioridad alta, esfuerzo bajo)

**Problema:** un paquete perdido o un upstream lento cuesta 2 s.

**Cambio:** en `forward`, enviar la consulta a todos los upstreams a la vez (en la práctica, dos) y quedarse con la primera respuesta válida. Las demás se cancelan con el `ctx`.

- Variante más conservadora (*hedging*): preguntar al primero, y si no contesta en unos 150 ms, preguntar también al segundo. Duplica menos tráfico, pero agrega un parámetro que hay que afinar. Para una red doméstica, el paralelo simple basta.
- Una respuesta SERVFAIL o REFUSED de un upstream no debe ganar si otro todavía puede contestar bien.
- Reducir `udpTimeout` de 2 s a unos 800 ms, porque ahora hay redundancia.

**Ganancia esperada:** desaparecen las esperas de 2 s. El tiempo típico pasa a ser el del upstream más rápido en ese momento.

**Prueba:** un upstream falso que nunca responde y otro que sí. La respuesta debe llegar en el tiempo del segundo.

### 3.2 Caché de respuestas reenviadas (prioridad alta, esfuerzo medio)

**Problema:** cada consulta repetida en la red vuelve a salir a internet (30–100 ms).

**Cambio:** una caché en memoria dentro del resolver.

- **Clave:** nombre en minúsculas, tipo, clase y bit DO de DNSSEC.
- **Duración:** el TTL más bajo de la respuesta, con un tope (por ejemplo 1 h). Las respuestas negativas (NXDOMAIN o NODATA) duran lo que indique el `minimum` del SOA, con un tope de unos 5 min (RFC 2308).
- **Al responder desde caché:** copiar el mensaje, poner el `Id` de la consulta y restar a los TTL el tiempo que pasó.
- **No se guardan:** SERVFAIL, respuestas truncadas ni respuestas locales. Las locales ya son instantáneas y cambian cuando se edita un dispositivo.
- **Tamaño limitado:** por ejemplo 10 000 entradas. Al llenarse, se borran las vencidas y, si no alcanza, cualquiera. Un mapa con mutex es suficiente, sin LRU ni dependencias nuevas.

**Ganancia esperada:** las consultas repetidas pasan de 30–100 ms a menos de 2 ms. En una casa casi todo se repite: los mismos sitios, las mismas apps y la telemetría de los dispositivos.

**Prueba:** un upstream falso que cuenta las consultas. La segunda consulta igual no debe llegarle, y el TTL debe bajar.

### 3.3 Servir datos vencidos si los upstreams fallan (prioridad media, esfuerzo bajo, requiere 3.2)

**Problema:** si se cae internet o los upstreams, todo falla de golpe.

**Cambio:** si todos los upstreams fallan y hay una entrada vencida en caché (por ejemplo, de menos de 1 día), responder con ella usando un TTL corto (unos 30 s), como describe el RFC 8767.

**Ganancia:** los sitios ya visitados siguen resolviendo durante cortes breves o reinicios del módem.

### 3.4 Pre-renovar las entradas populares (prioridad baja, requiere 3.2)

Cuando a una entrada le queda menos del 10 % de su TTL y alguien la pide, se responde desde caché y se renueva en segundo plano. Así los nombres frecuentes nunca vencen. Conviene hacerlo solo si las métricas (punto 4) muestran muchas consultas que se pierden por vencimiento.

### 3.5 TTL local más largo para dispositivos con IP fija (prioridad baja, esfuerzo mínimo)

- Dispositivos registrados por **IP**: TTL de 5–10 min, porque su dirección no cambia sola.
- Dispositivos registrados por **MAC** y servicios web: mantener 60 s, porque la IP puede cambiar o depende de la ruta del cliente.

Menos consultas a la Pi, con una ganancia pequeña, porque las respuestas locales ya son rápidas.

### 3.6 Evitar la copia completa del estado por consulta (prioridad baja)

Cambiar `Snapshot()` en el camino del DNS por un `atomic.Pointer[State]`. `Update` publicaría un estado nuevo e inmutable, y los lectores lo usarían sin copiarlo ni bloquear. Solo vale la pena con cientos de dispositivos o si el perfil de CPU lo muestra. Hoy no es un cuello de botella.

### 3.7 Alternativa sin código: un resolver con caché detrás

Si no se quiere implementar 3.2, se puede instalar `unbound` en la Pi escuchando en `127.0.0.1:5335` y usarlo como único upstream de dns-home. `unbound` ya hace caché, renovación anticipada y entrega de datos vencidos. A cambio se agrega otro servicio que mantener, y el "un solo binario" deja de serlo. Por eso es preferible 3.1 más 3.2 dentro de dns-home.

## 4. Medir antes y después

Sin métricas no se sabe si un cambio ayudó. Propuesta mínima:

- Un contador por resultado (`local`, `cache_hit`, `forwarded`, `servfail`) y la latencia de reenvío, escritos en un log `Info` cada 10 min o mostrados en la página de Settings. No hace falta Prometheus.
- Mismo banco de pruebas que se usó en el diagnóstico:

```sh
# nombres nuevos (sin caché): mide la latencia de reenvío y los timeouts
for i in $(seq 30); do dig @192.168.0.39 +tries=1 prueba$i.com | grep 'Query time'; done | sort -t: -k2 -n | tail -5

# nombre repetido: con caché (3.2) debería dar 0–2 ms desde la segunda vez
for i in $(seq 10); do dig @192.168.0.39 example.com | grep 'Query time'; done

# comparar upstreams desde la Pi
for srv in 1.1.1.1 8.8.8.8 9.9.9.9; do
  echo "== $srv"
  for i in $(seq 20); do dig @$srv +tries=1 +time=3 $srv-$i-x.com | grep 'Query time'; done \
    | awk '{print $4}' | sort -n | awk '{a[NR]=$1} END {print "median", a[int(NR/2)+1], "ms  max", a[NR], "ms"}'
done
```

Para pruebas de carga se puede usar `dnsperf` (paquete `dnsperf`) con una lista de nombres reales.

## 5. Plan sugerido

| Paso | Cambio | Archivos | Resultado esperado |
|---|---|---|---|
| 1 | Upstreams en paralelo y timeout de 800 ms (3.1) | `internal/resolver/resolver.go` | Sin esperas de 2 s |
| 2 | Caché con TTL y respuestas negativas (3.2) | `internal/resolver/cache.go` (nuevo) y `resolver.go` | Repetidas en < 2 ms |
| 3 | Contadores y latencia en el log (4) | `internal/resolver` | Ver la tasa de aciertos de caché |
| 4 | Datos vencidos si fallan los upstreams (3.3) | `cache.go` | Resiste cortes breves |
| 5 | Solo si las métricas lo piden: 3.4, 3.5, 3.6 | – | Ajustes finos |

Cada paso con su prueba en `resolver_internal_test.go`, usando un upstream falso (`dns.Server` local en `127.0.0.1:0`). Además, `golangci-lint run ./...` debe seguir en 0 problemas.

## 6. Fuera de alcance

- **DNS over TLS/HTTPS hacia los upstreams:** mejora la privacidad, no la velocidad. Agrega un handshake y, sin caché, sería más lento.
- **IPv6 o AAAA por MAC:** no afecta la velocidad.
- **El Wi-Fi de los clientes**, como AWDL en macOS: se resuelve en cada dispositivo, no en dns-home.
