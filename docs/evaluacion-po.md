# Evaluación de producto: plan de velocidad y resiliencia de dns-home

**7 de diciembre de 2026 · Evaluación como Product Owner de `docs/investigacion-velocidad-dns.md` (fases 0–5).**

El plan técnico es sólido y está bien documentado. Pero se escribió desde la ingeniería de DNS, no desde quien usa dns-home: una persona que administra la red de su casa, con 10 a 40 dispositivos, y que no es experta en DNS. Este documento se pregunta qué nota esa familia, qué no nota, qué riesgos le trae y cuál es el mínimo que vale la pena construir.

---

## Resumen

1. **El problema que se sintió hoy ya está resuelto sin código.** Las esperas de 2 s venían de la Pi en Wi-Fi; con cable desaparecieron. Hoy dns-home tarda lo mismo que preguntar directo a 8.8.8.8 (32–34 ms), y eso nadie lo percibe como lento.
2. **Lo que una familia sí nota son las esperas de segundos y los nombres que «no existen» recién creados.** No nota pasar de 33 ms a 1 ms.
3. **MVP: «nunca más una espera de 2 s» + «un dispositivo nuevo resuelve enseguida» + reenvío correcto.** Son las fases 1 (reducida) y el SOA de la fase 3, con un panel de salud mínimo de la fase 0. La caché queda para después, condicionada a medir.
4. **Se descartan o posponen** los datos vencidos, el prefetch, los TTL locales diferenciados, el estado atómico, DoT/DoH y Unbound como parte del producto.
5. **Ningún ajuste nuevo en la UI.** Tamaño de caché, umbral del hedge o ventana de datos vencidos son decisiones del producto, no del usuario. Lo único configurable sigue siendo la lista de upstreams, ahora con una guía y un aviso.

---

## 1. Evaluación desde el valor para el usuario

### Qué nota realmente una familia

| Mejora del plan | ¿Lo nota el usuario? | Valor | Esfuerzo | Veredicto |
|---|---|---|---|---|
| **Hedge + timeouts cortos** (fase 1) | **Sí.** Una página que se queda «pensando» 2 s, o un video que tarda en arrancar, se nota. Hoy, con cable, pasa poco; pero vuelve a pasar si el upstream tiene un mal momento, si alguien deja la Pi en Wi-Fi o si se cae un upstream entero (hoy cada consulta paga 2 s antes de ir al segundo). | Alto (protege de la cola) | Medio-bajo | **MVP** |
| **Upstream caído de forma continua** (pausa de 5–30 s) | **Sí.** Sin esto, con el primario muerto toda la navegación va lenta, no solo una consulta. | Alto | Bajo | **MVP** |
| **SOA en los negativos locales** (sección 9) | **Sí, y es frustrante.** «Agregué la impresora y en la laptop de Windows no aparece»: si el equipo preguntó antes de darlo de alta, guarda el «no existe» hasta 15 min. Es el típico problema que hace pensar que dns-home no funciona. | Alto | Bajo | **MVP** |
| **ID nuevo, validar la pregunta, EDNS 1232** (fase 1) | No se ve. Pero es un fallo de seguridad real, barato de corregir, y es requisito para cualquier caché. | Medio (confianza) | Bajo | **MVP** |
| **Panel de salud mínimo** (fase 0, reducida) | **Sí, si responde a «¿es mi internet o es dns-home?»**. Hoy, para saberlo, hubo que medir a mano con `dig`. Una lista de 30 contadores, en cambio, no le sirve a nadie en casa. | Medio | Bajo | **MVP (versión mínima)** |
| **Caché + coalescencia** (fase 2) | **Casi no.** Ahorra unos 16 ms en promedio por nombre externo (con 50 % de aciertos), por debajo de lo que una persona percibe. Además, el navegador y el sistema operativo ya guardan sus propias respuestas. Ayuda algo cuando varios equipos piden lo mismo (TV, teléfonos, consolas). | Bajo-medio | Medio, con mucha superficie de errores (TTL, negativos, truncadas, límites) | **Después del MVP, solo si los datos lo justifican** |
| **Datos vencidos al fallar** (fase 3) | Muy poco. Si se cae internet, tener la IP de youtube.com no sirve: no hay a dónde conectarse. Solo ayuda si fallan los upstreams DNS pero internet sigue arriba, algo raro. Los nombres locales, que es lo que importa en un corte, **ya funcionan hoy** sin internet. | Bajo | Medio | **Posponer** |
| **Prefetch** (fase 4) | No. Ahorra 32 ms en algunos vencimientos. | Muy bajo | Bajo-medio | **Descartar por ahora** |
| **TTL local diferenciado, estado atómico** (fase 5) | No. Ahorra microsegundos o algunas consultas por minuto en la LAN. | Nulo | Bajo | **Descartar** |
| **DoT / DoH / DoQ** | No en velocidad. Sería una función de privacidad, que es otra conversación. | — | Medio | **Fuera de alcance** |
| **Unbound como control** | No es del producto; es un experimento del desarrollador. | — | Bajo | **Opcional, fuera del producto** |
| **Límites de concurrencia (32/64/32/256)** | No, a esta escala. | Bajo | Bajo | Solo lo que el hedge necesite para no lanzar envíos sin límite |

### Lo sobredimensionado

- **La caché como «lo único que hace a dns-home más rápido».** Es cierto técnicamente, pero la ganancia (~16–24 ms de promedio) es invisible para una persona. La pregunta de producto no es «¿puede ser más rápido que el upstream?», sino «¿se nota lento alguna vez?». Y eso lo resuelve el hedge.
- **La metodología de medición** (dnspyre, `tc netem`, 10 000 consultas, 3 corridas alternadas) está bien para validar la caché, pero es demasiado para el MVP. Para aceptar el MVP basta `dig` contra un upstream inexistente (ver historias).
- **Los contadores de la sección 7.** Una casa no necesita histogramas de 16 rangos ni «multiplicación de tráfico» en la UI. Pueden existir internamente para el desarrollador, pero la UI muestra 3 o 4 datos.

### Riesgos de producto

| Riesgo | Dónde | Qué puede pasar | Mitigación |
|---|---|---|---|
| **Mezclar Google y Quad9** | Configuración actual (`8.8.8.8, 9.9.9.9`) | Quad9 bloquea dominios de amenazas y Google no. Con hedge, el mismo sitio puede abrir o no según quién conteste primero. Para el usuario parece un fallo aleatorio, imposible de diagnosticar. Hoy ya pasa en serie cuando falla Google, pero el hedge lo hace más frecuente. | Recomendar en la UI y en el README pares del mismo proveedor. Aviso no bloqueante en Ajustes cuando la lista mezcla proveedores con políticas distintas. La decisión queda al dueño (ver decisiones abiertas). |
| **Servir datos vencidos** | Fase 3 | Un sitio que cambió de IP queda «roto» durante horas; una IP vieja puede pertenecer ya a otro. Si el usuario no sabe que dns-home guarda datos viejos, nunca va a sospechar de él. | Posponer. Si se hace, ventana corta y visible en el panel («N respuestas viejas servidas»). |
| **Caché que tapa cambios** | Fase 2 | Que una edición de dispositivo no se vea, o que un negativo tape un positivo. | Los nombres locales nunca entran en la caché (ya está en el plan). Criterio de aceptación explícito. |
| **Complejidad en la UI** | Fases 0–4 | Convertir Ajustes en un panel de perillas de DNS (tamaño de caché, umbral del hedge, ventana de datos vencidos, prefetch) que el usuario no sabe decidir. | Ninguna perilla nueva. Valores fijos elegidos por el producto. |
| **El default de una instalación nueva** | `store.go`: `1.1.1.1, 8.8.8.8` | Desde esta red, 1.1.1.1 fue el más lento medido (99 ms de mediana). Otra casa podría medir otra cosa. | Decisión abierta. Como mínimo, la guía del README para medir. |
| **Hedge que duplica tráfico** | Fase 1 | Si el umbral es bajo, se mandan dos consultas casi siempre: más tráfico hacia los proveedores y más datos para dos empresas. | Umbral de 100 ms y criterio de < 5 % de duplicados. |
| **Expectativa de «más rápido»** | Comunicación | El usuario actualiza esperando navegar más rápido y no nota nada. | Comunicar la versión como «sin esperas largas» y «dispositivos nuevos al instante», no como «DNS más rápido». |

---

## 2. Priorización y MVP

### Criterio

Valor percibido por la familia ÷ esfuerzo, con un filtro previo: lo que es de seguridad y barato entra siempre.

### MVP: «sin esperas largas y sin nombres fantasma»

El MVP entrega el beneficio principal: **que el DNS no sea nunca la razón de una espera de segundos, y que un dispositivo recién dado de alta resuelva enseguida en todos los equipos.**

1. **Reenvío correcto.** ID nuevo hacia el upstream, validar la pregunta de la respuesta y EDNS 1232. Invisible, pero obligatorio.
2. **Hedge con timeouts cortos.** Segundo upstream a los ~100 ms si el primero no contestó (o al instante si da error); plazo total de 1–1,5 s en lugar de 5 s.
3. **Upstream caído.** Tras varios fallos seguidos, se deja de usar como primero durante un rato y se prueba de nuevo después.
4. **SOA en NXDOMAIN y NODATA locales**, con MINIMUM de 5 s.
5. **Panel de salud mínimo** en Ajustes: latencia típica y fallos por upstream, y cuántas consultas tardaron más de 1 s.
6. **Aviso al mezclar políticas de upstream**, si el dueño decide hacerlo (decisión abierta 1).
7. **README actualizado** (sección 4).

Esfuerzo estimado: una fase «media», menor que la fase 1 completa del plan, porque deja fuera el orden adaptativo por media móvil, los cuatro límites de concurrencia y el FORMERR.

### Después del MVP, condicionado a datos

| Orden | Qué | Condición para hacerlo |
|---|---|---|
| 2 | **Caché + coalescencia** (fase 2 del plan, con los mismos límites y reglas) | Que el panel muestre, tras 1–2 semanas, un volumen de consultas externas repetidas que justifique la complejidad. Primero, contar cuántas consultas externas repiten nombre dentro de su TTL (contador barato, sin caché). |
| 3 | **Orden adaptativo de upstreams** (media móvil, banda del 20 %) | Que el panel muestre que el primario configurado suele ser el más lento. |
| 4 | **Datos vencidos** | Que haya cortes reales de los upstreams DNS con internet arriba, o que el dueño lo pida explícitamente. |

### Descartado (por ahora)

- Prefetch: no se percibe y agrega tráfico.
- TTL local diferenciado y estado atómico: ganancias invisibles.
- DoT/DoH/DoQ: no dan velocidad. Si algún día se quiere privacidad, es otra iniciativa.
- Unbound dentro del producto. Como experimento del desarrollador, libre.
- Migrar a miekg/dns v2: no hay prisa.
- Cambiar el dominio por defecto: ya es `home.arpa`; la instalación del dueño usa `home` por decisión propia.

---

## 3. Historias de usuario

Convención para las pruebas: `PI` es la IP de la Pi. `192.0.2.1` y `192.0.2.2` son direcciones de documentación (RFC 5737) que nunca contestan, útiles para simular un upstream caído sin herramientas especiales. Los nombres aleatorios (`prueba-$RANDOM.com`) evitan acertar en cachés intermedias.

### H1. Sin esperas largas cuando un upstream falla

**Como** persona que navega en casa, **quiero** que una consulta no se quede esperando segundos porque un servidor DNS de internet no contestó, **para** que las páginas y los videos abran sin pausas.

Criterios de aceptación:

1. Con los upstreams `192.0.2.1, 8.8.8.8` (el primario nunca contesta), `dig @PI prueba-$RANDOM.com` responde en **menos de 300 ms** en 20 de 20 intentos. Hoy tarda unos 2 000 ms.
2. Con el mismo ajuste, tras como mucho 10 consultas, las siguientes ya no pagan la espera del primario: la mediana de 20 consultas vuelve a quedar a **menos de 20 ms** de lo que tarda `dig @8.8.8.8` directo.
3. Con los upstreams `192.0.2.1, 192.0.2.2` (los dos caídos), `dig @PI prueba-$RANDOM.com` devuelve SERVFAIL en **≤ 1,5 s** (hoy 5 s), y `dig @PI <dispositivo>.home.arpa` sigue respondiendo en **< 10 ms** durante todo ese tiempo.
4. Con upstreams sanos (`8.8.8.8, 8.8.4.4`), en una hora de uso normal, las consultas enviadas al segundo upstream son **< 5 %** del total (visible en el panel, H4).
5. Al volver a poner un upstream que funcione, la primera consulta después de la pausa vuelve a usarlo (como mucho 30 s más tarde).

### H2. Un dispositivo nuevo resuelve enseguida

**Como** quien administra la red, **quiero** que un dispositivo que acabo de dar de alta resuelva en todos los equipos, aunque alguno lo haya buscado antes de crearlo, **para** no pensar que dns-home está roto.

Criterios de aceptación:

1. `dig @PI noexiste.home.arpa` devuelve NXDOMAIN **con un registro SOA en la sección AUTHORITY**, cuyo MINIMUM y TTL son **5 s**.
2. `dig @PI AAAA <dispositivo-con-ipv4>.home.arpa` devuelve **NOERROR sin respuestas y con SOA** (no NXDOMAIN).
3. Secuencia completa: `dig nuevo.home.arpa` desde un cliente (NXDOMAIN) → alta de `nuevo` en la UI → en **≤ 10 s**, el mismo cliente resuelve `nuevo.home.arpa` sin vaciar su caché a mano. Se verifica al menos en Linux (systemd-resolved), en macOS (`dscacheutil -q host -a name nuevo.home.arpa`) y, si hay uno disponible, en Windows (`Resolve-DnsName nuevo.home.arpa`).
4. Un nombre local inexistente nunca genera una consulta a los upstreams (ya es así; se mantiene).

### H3. Respuestas de internet que no se pueden falsificar

**Como** dueño de la red, **quiero** que dns-home solo acepte respuestas que correspondan a la pregunta que hizo, **para** que nadie de fuera pueda colar una dirección falsa.

Criterios de aceptación:

1. El ID que dns-home envía al upstream es distinto del ID del cliente, y el cliente recibe su propio ID (`dig` no muestra «ID mismatch»). Lo verifican las pruebas unitarias.
2. Una respuesta del upstream cuya pregunta (nombre, tipo o clase) no coincida se descarta y se espera otra; lo verifica una prueba con un upstream falso.
3. `dig @PI +bufsize=4096 example.com` funciona igual que antes; hacia el upstream se anuncian 1 232 bytes. Una respuesta truncada se repite por TCP.
4. Ningún cambio visible en la UI.

### H4. Saber si el problema es mi internet o dns-home

**Como** quien administra la red, **quiero** ver de un vistazo si los servidores DNS de internet están respondiendo bien, **para** saber dónde buscar cuando «internet va lento» sin tener que usar `dig`.

Qué ve el usuario (una tarjeta «Estado» en Ajustes, debajo de la de DNS):

```
Estado del DNS                          desde el último reinicio, hace 3 días
  8.8.8.8   típica 31 ms   ·  0 sin respuesta
  8.8.4.4   típica 33 ms   ·  2 sin respuesta
  Consultas lentas (más de 1 s): 0 de 41 230
```

- Si un upstream tarda más de 500 ms de forma típica, se marca **Lento** con un texto: «Este servidor tarda mucho; prueba otro (ver la guía)». Así se habría detectado el módem de 3 s.
- Si un upstream está en pausa por fallos (H1), se marca **Sin respuesta** con la hora del último fallo.
- Los contadores viven en memoria y se reinician con el servicio; la tarjeta lo dice.
- No se muestran nombres consultados ni IPs de clientes.

Criterios de aceptación:

1. Tras 20 `dig @PI prueba-$RANDOM.com`, el total de la tarjeta sube en 20 y la latencia típica de cada upstream queda a ±10 ms de lo que mide `dig @<upstream>` directo desde la Pi.
2. Con `192.0.2.1` como primario, tras 10 consultas la tarjeta lo muestra como «Sin respuesta».
3. Con un upstream de más de 500 ms típicos, aparece «Lento».
4. La página funciona sin JavaScript (convención del proyecto).

### H5. Elegir upstreams sin saber de DNS

**Como** quien administra la red, **quiero** que Ajustes me diga qué servidores poner y me avise si mi combinación puede comportarse de forma rara, **para** no tener que investigar proveedores.

Qué ve el usuario:

- El texto de ayuda del campo «Upstream DNS servers» deja de sugerir `1.1.1.1, 8.8.8.8` y recomienda dos direcciones del mismo proveedor, por ejemplo: «Usa dos direcciones del mismo proveedor: `8.8.8.8, 8.8.4.4` (Google) o `9.9.9.9, 149.112.112.112` (Quad9, bloquea sitios peligrosos). No pongas tu router.»
- Si la lista mezcla proveedores conocidos con políticas de filtrado distintas, al guardar se muestra un aviso **que no impide guardar**: «Quad9 bloquea sitios peligrosos y Google no. Con los dos, un mismo sitio puede abrir unas veces y otras no.»
- Si la lista incluye una IP privada (como el router), aviso: «Los routers suelen ser lentos como DNS. Mira la tarjeta Estado.»

Criterios de aceptación:

1. Guardar `8.8.8.8, 9.9.9.9` funciona y muestra el aviso de mezcla.
2. Guardar `8.8.8.8, 8.8.4.4` o `9.9.9.9, 149.112.112.112` no muestra avisos.
3. Guardar `192.168.0.1` funciona y muestra el aviso del router.
4. No aparece ningún ajuste nuevo (ni selector de proveedor, ni umbrales, ni caché).

### H6 (después del MVP). Repetir nombres populares sin salir a internet

**Como** familia con varios equipos que consultan lo mismo, **quiero** que una respuesta ya conocida salga de la Pi, **para** ahorrar tiempo y tráfico. Solo se hace si se cumple la condición de la sección 2.

Criterios de aceptación (de la fase 2 del plan, traducidos a `dig`):

1. Dos `dig @PI example.com` seguidos: el segundo muestra `Query time: ≤ 2 msec` y un TTL menor que el primero.
2. Editar un dispositivo en la UI: el siguiente `dig @PI <dispositivo>.home.arpa` ya muestra el cambio.
3. Un `dig AAAA` negativo no impide que `dig A` del mismo nombre responda.
4. La tarjeta Estado agrega una línea: «Respondidas desde la Pi: 42 %».
5. Sin ajustes nuevos: el tamaño de la caché es fijo.

---

## 4. Documentación de usuario

### README: cambios

1. **Nueva subsección «Choosing upstream servers»** (dentro de Settings o de Day-to-day):
   - Recomendar dos direcciones del mismo proveedor y explicar en una línea la diferencia: Google (sin filtro) o Quad9 (bloquea dominios peligrosos). Mencionar Cloudflare (`1.1.1.1, 1.0.0.1`) como otra opción sin filtro.
   - Por qué no mezclar proveedores con políticas distintas.
   - Por qué no usar el router: suele reenviar lento (aquí, ~3 s).
   - Cómo medir desde la Pi cuál es más rápido en tu red, con un nombre aleatorio para no medir la caché del proveedor:
     ```sh
     for s in 8.8.8.8 8.8.4.4 9.9.9.9 149.112.112.112 1.1.1.1; do
       echo "$s $(dig @$s prueba-$RANDOM.com | grep 'Query time')"; done
     ```
   - Mencionar la tarjeta Estado (H4) como forma de verlo sin comandos.
2. **Requirements:** agregar «Conecta la Pi por cable si puedes». Una Pi en Wi-Fi que pierde un paquete hace esperar a toda la casa.
3. **Troubleshooting, entradas nuevas:**
   - **«Some pages pause for a second or two before loading.»** Revisar la tarjeta Estado: un upstream Lento o Sin respuesta, cambiarlo. Si los upstreams se ven bien, revisar si la Pi está en Wi-Fi (`ip route get 8.8.8.8` muestra `wlan0`) y medir pérdidas con `ping -c 100 <router>`.
   - **«I added a device but one computer still can't find it.»** Si ese equipo lo buscó antes de crearlo, puede haber guardado el «no existe». Con H2 se corrige solo en segundos; si no, vaciar la caché del equipo: `sudo resolvectl flush-caches` (Linux), `sudo dscacheutil -flushcache; sudo killall -HUP mDNSResponder` (macOS), `ipconfig /flushdns` (Windows).
   - **«A site opens on one device but not on another.»** Si los upstreams mezclan Quad9 con otro proveedor, ver «Choosing upstream servers».
4. **Settings (texto de la UI):** cambiar el ejemplo `1.1.1.1, 8.8.8.8` del campo de upstreams (H5).
5. **No documentar** perillas internas (umbral del hedge, plazos), porque no son configurables.

### Documentos internos

- `docs/investigacion-velocidad-dns.md`: agregar al inicio un enlace a esta evaluación y marcar las fases 3 a 5 como «pospuestas por decisión de producto».
- `docs/optimizacion-velocidad.md` queda reemplazado por la investigación final; conviene archivarlo o borrarlo para que no haya dos planes.

---

## 5. Decisiones abiertas para el dueño del proyecto

| # | Decisión | Opciones | Recomendación de PO |
|---|---|---|---|
| 1 | **Política de upstreams en la instalación del dueño** | (a) Google: `8.8.8.8, 8.8.4.4`, lo más rápido medido. (b) Quad9: `9.9.9.9, 149.112.112.112`, filtra amenazas y es ~28 ms más lento en la mediana, imperceptible. (c) Mantener la mezcla y aceptar por escrito que los resultados pueden diferir. | Para una familia, **(b) Quad9** protege más de lo que cuesta. Si se prioriza la velocidad, (a). Evitar (c). Antes de decidir, medir 8.8.4.4 y 149.112.112.112, que no se midieron. |
| 2 | **Default para instalaciones nuevas** | Mantener `1.1.1.1, 8.8.8.8` (dos sin filtro, coherente); pasar a Google o Quad9 pareados. | Pasar a un par del **mismo proveedor**, el mismo que se elija en 1. Solo afecta a instalaciones nuevas. |
| 3 | **¿Avisar al mezclar políticas (H5)?** | Avisar sin bloquear; no avisar y solo documentar; bloquear. | Avisar sin bloquear. Requiere mantener una lista corta de proveedores conocidos (Google, Quad9, Cloudflare con y sin filtro). |
| 4 | **Plazo total de una consulta externa** | 1 s o 1,5 s. | Empezar con 1,5 s: con cable no hay pérdidas que lo justifiquen más corto, y un nombre raro puede tardar más de 1 s legítimamente. Bajarlo solo si la tarjeta lo justifica. |
| 5 | **¿Datos vencidos algún día? ¿Cuánto tiempo?** | No hacerlo; 1 h; 6 h (propuesta del plan); 1 día (RFC/Unbound). | **No hacerlo** en esta iniciativa. Si se retoma, **1 h** como máximo y visible en la tarjeta Estado: con más tiempo, el riesgo de sitios rotos sin explicación supera el beneficio. |
| 6 | **¿Caché, sí o no?** | Hacerla después del MVP; condicionarla a datos; no hacerla. | Condicionarla: primero contar repeticiones de nombres externos dentro de su TTL durante 1–2 semanas. Si son menos del ~30 % de las consultas externas, no compensa la complejidad. |
| 7 | **¿Cómo se comunica la versión?** | «DNS más rápido»; «sin esperas largas, dispositivos nuevos al instante». | La segunda. La mediana no va a cambiar y prometer velocidad crea una expectativa que no se cumple. |
| 8 | **Retención de los contadores** | Solo en memoria (se pierden al reiniciar); persistir un resumen diario. | Solo en memoria, como dice el plan: no escribir en la SD y no guardar historial de consultas. |

---

## Cómo sabremos que el MVP funcionó

- Los criterios de H1 y H2 pasan con `dig` desde un equipo de la red.
- Durante dos semanas de uso normal, la tarjeta Estado muestra **0 consultas de más de 1,5 s** que no sean fallos reales de internet.
- Nadie de la casa vuelve a reportar «agregué X y no aparece».
- La UI de Ajustes no ganó ningún campo nuevo.
