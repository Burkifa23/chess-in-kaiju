# Caddy with the layer4 module, so it can put TLS in front of the raw TCP
# game port as well as the WebSocket. Both are pinned: caddy-l4 tracks Caddy
# closely, and an unpinned build can break on any day. These are the versions
# the Caddyfile was validated with.
FROM caddy:2.11.7-builder AS build
RUN xcaddy build v2.11.7 --with github.com/mholt/caddy-l4@v0.1.2

FROM caddy:2.11.7
COPY --from=build /usr/bin/caddy /usr/bin/caddy
