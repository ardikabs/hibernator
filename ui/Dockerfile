# syntax=docker/dockerfile:1

FROM node:26-alpine AS deps
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci

FROM node:26-alpine AS builder
WORKDIR /app
COPY --from=deps /app/node_modules ./node_modules
COPY . .
ENV NEXT_TELEMETRY_DISABLED=1
# Fixed asset namespace baked into the HTML at build time, so one image serves any user prefix.
# Use --build-arg BFF_ASSET_PREFIX=none for plain standalone use. See README "Serving under a sub-path".
ARG BFF_ASSET_PREFIX=/_hibernator
ENV BFF_ASSET_PREFIX=$BFF_ASSET_PREFIX
ARG VERSION=dev
ENV NEXT_PUBLIC_APP_VERSION=$VERSION
RUN mkdir -p public && npm run build

FROM node:26-alpine AS runner
WORKDIR /app
ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1
ENV PORT=3000
ENV HOSTNAME=0.0.0.0

RUN addgroup --system --gid 1001 nodejs && \
    adduser --system --uid 1001 -G nodejs nextjs

COPY --from=builder --chown=nextjs:nodejs /app/public ./public
COPY --from=builder --chown=nextjs:nodejs /app/.next/standalone ./
COPY --from=builder --chown=nextjs:nodejs /app/.next/static ./.next/static

USER nextjs
EXPOSE 3000
CMD ["node", "server.js"]
