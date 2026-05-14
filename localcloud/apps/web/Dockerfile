FROM node:22-bookworm

WORKDIR /src/apps/web
RUN corepack enable && corepack prepare pnpm@10.33.0 --activate
COPY apps/web/package.json apps/web/pnpm-lock.yaml ./
RUN pnpm install
COPY apps/web ./

EXPOSE 5173
CMD ["pnpm", "dev", "--host", "0.0.0.0"]
