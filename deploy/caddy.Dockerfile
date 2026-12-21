# Builds the dashboard and serves it with Caddy, which also proxies /api to serve.
# The "frontend" build context is wids-frontend (see docker-compose.yml).
FROM node:24-alpine AS web
WORKDIR /app
COPY --from=frontend package.json package-lock.json .npmrc ./
RUN npm ci --no-audit --no-fund
# Copy only the build inputs: never the host's node_modules or dist.
COPY --from=frontend index.html vite.config.ts tsconfig.json ./
COPY --from=frontend src ./src
COPY --from=frontend public ./public
RUN npm run build

FROM caddy:2-alpine
COPY Caddyfile /etc/caddy/Caddyfile
COPY --from=web /app/dist /srv
