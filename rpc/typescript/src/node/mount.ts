// A mount for a server of node:http that the application owns.

import type { RuntimeInternals } from "../runtime.ts";
import { isRoute, type Mount, mountOf, openRoutes } from "../serving.ts";
import { answerNode, type NodeRequest, type NodeResponse, pathOf } from "./http.ts";

/** The wire's routes in a server the application owns, of `node:http` or of `fetch`. */
export interface NodeMount extends Mount {
  /**
   * Answers a request under `/_caravan/` and gives `true`. For any other path it
   * gives `false` and has touched nothing. Give it the requests of the server's
   * `checkContinue` event too, or Node asks a client for its body before the
   * request is checked.
   */
  node(request: NodeRequest, response: NodeResponse): boolean;
}

/** Mounts `wagons`, or the role's when none are given. Throws `StartupRefusal`. */
export function mountNode(runtime: RuntimeInternals, wagons: unknown): NodeMount {
  const routes = openRoutes(runtime, wagons);
  return mountOf(routes, {
    node(request: NodeRequest, response: NodeResponse): boolean {
      if (!isRoute(pathOf(request.url))) return false;
      // Draining alone ends no connection: they are the application's.
      void answerNode(routes.dispatch, request, response, () => false);
      return true;
    },
  });
}
