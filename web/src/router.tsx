import { createRootRoute, createRoute, createRouter, Link } from "@tanstack/react-router";
import { AppShell } from "./components/AppShell";
import { HomePage } from "./pages/HomePage";
import { ChatPage } from "./pages/ChatPage";
import { WorkPage } from "./pages/WorkPage";
import { BotsPage } from "./pages/BotsPage";
import { ToolsPage } from "./pages/ToolsPage";
import { KnowledgePage } from "./pages/KnowledgePage";
import { AccessPage } from "./pages/AccessPage";
import { CMDBPage } from "./pages/CMDBPage";
import { ProjectsPage } from "./pages/ProjectsPage";
import { EventsPage } from "./pages/EventsPage";
import { ModelsPage } from "./pages/ModelsPage";
import { ObservabilityPage } from "./pages/ObservabilityPage";
import { DebugPage } from "./pages/DebugPage";
import { IntegrationsPage } from "./pages/IntegrationsPage";

function NotFound() {
  return (
    <section className="page">
      <div className="empty-state">
        <h3>页面不存在</h3>
        <p>没有找到这个地址。</p>
        <Link className="btn primary" to="/">
          返回主页
        </Link>
      </div>
    </section>
  );
}

const rootRoute = createRootRoute({
  component: AppShell,
  notFoundComponent: NotFound,
});

const homeRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: HomePage,
});

const chatRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/chat",
  component: ChatPage,
});

const workRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/work",
  component: WorkPage,
});

const botsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/bots",
  component: BotsPage,
});

const toolsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/tools",
  component: ToolsPage,
});

const knowledgeRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/knowledge",
  component: KnowledgePage,
});

const accessRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/access",
  component: AccessPage,
});

const cmdbRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/cmdb",
  component: CMDBPage,
});

const projectsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/projects",
  component: ProjectsPage,
});

const eventsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/events",
  component: EventsPage,
});

const modelsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings/models",
  component: ModelsPage,
});

const integrationsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings/integrations",
  component: IntegrationsPage,
});

const observabilityRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings/observability",
  component: ObservabilityPage,
});

const debugRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings/debug",
  component: DebugPage,
});

const routeTree = rootRoute.addChildren([
  homeRoute,
  chatRoute,
  workRoute,
  botsRoute,
  toolsRoute,
  knowledgeRoute,
  accessRoute,
  cmdbRoute,
  projectsRoute,
  eventsRoute,
  integrationsRoute,
  modelsRoute,
  observabilityRoute,
  debugRoute,
]);

export const router = createRouter({
  routeTree,
  basepath: "/ui",
  defaultPreload: false,
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
