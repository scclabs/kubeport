import { describe, expect, it } from "bun:test";
import { href, parseRoute } from "../src/router";

describe("console hash router", () => {
  it("parses overview routes with optional workspace", () => {
    expect(parseRoute("")).toEqual({ view: "overview", workspace: undefined });
    expect(parseRoute("#/")).toEqual({ view: "overview", workspace: undefined });
    expect(parseRoute("#/overview?workspace=team-a")).toEqual({
      view: "overview",
      workspace: "team-a",
    });
  });

  it("parses flat resource routes without a cluster segment", () => {
    expect(parseRoute("#/devboxes")).toEqual({
      view: "resource",
      tab: "devboxes",
      workspace: undefined,
    });
    expect(parseRoute("#/trainjobs?workspace=team-a")).toEqual({
      view: "resource",
      tab: "trainjobs",
      workspace: "team-a",
    });
    expect(parseRoute("#/resourcepools")).toEqual({
      view: "resource",
      tab: "resourcepools",
      workspace: undefined,
    });
    expect(parseRoute("#/resourcepools?cluster=bj-1")).toEqual({
      view: "resource",
      tab: "resourcepools",
      workspace: undefined,
      cluster: "bj-1",
    });
    expect(parseRoute("#/resourcepools?cluster=bj-1&action=create&workspace=team-a")).toEqual({
      view: "resource",
      tab: "resourcepools",
      workspace: "team-a",
      cluster: "bj-1",
      action: "create",
    });
    expect(parseRoute("#/devboxes?workspace=team-a&name=dev-1&cluster=sh-1")).toEqual({
      view: "resource",
      tab: "devboxes",
      workspace: "team-a",
      inspect: "dev-1",
      cluster: "sh-1",
    });
    expect(parseRoute("#/clouddisks?cluster=bj-1&action=create")).toEqual({
      view: "resource",
      tab: "clouddisks",
      workspace: undefined,
      cluster: "bj-1",
      action: "create",
    });
  });

  it("parses workspace, clusters, metering, users, and settings routes", () => {
    expect(parseRoute("#/clusters")).toEqual({ view: "clusters" });
    expect(parseRoute("#/workspaces")).toEqual({ view: "workspace" });
    expect(parseRoute("#/workspaces/team-a")).toEqual({
      view: "workspace",
      workspace: "team-a",
    });
    expect(parseRoute("#/metering/pricing?workspace=team-a")).toEqual({
      view: "pricing",
    });
    expect(parseRoute("#/pricing")).toEqual({
      view: "pricing",
    });
    expect(parseRoute("#/users?workspace=team-a")).toEqual({ view: "users" });
    expect(parseRoute("#/users")).toEqual({ view: "users" });
    expect(parseRoute("#/aigateway")).toEqual({
      view: "aigateway",
      tab: undefined,
      workspace: undefined,
    });
    expect(parseRoute("#/aigateway/keys?workspace=team-a")).toEqual({
      view: "aigateway",
      tab: "keys",
      workspace: "team-a",
    });
    expect(parseRoute("#/settings")).toEqual({ view: "settings" });
  });

  it("formats hrefs cleanly with optional cluster and action params", () => {
    expect(href({ view: "overview" })).toBe("#/");
    expect(href({ view: "overview", workspace: "team a" })).toBe("#/?workspace=team%20a");
    expect(href({ view: "resource", tab: "devboxes" })).toBe("#/devboxes");
    expect(href({ view: "resource", tab: "trainjobs", workspace: "team-a" })).toBe(
      "#/trainjobs?workspace=team-a",
    );
    expect(href({ view: "resource", tab: "resourcepools", cluster: "bj-1", action: "create" })).toBe(
      "#/resourcepools?cluster=bj-1&action=create",
    );
    expect(
      href({ view: "resource", tab: "devboxes", workspace: "team-a", inspect: "dev-1", cluster: "sh-1" }),
    ).toBe("#/devboxes?workspace=team-a&name=dev-1&cluster=sh-1");
    expect(href({ view: "clusters" })).toBe("#/clusters");
    expect(href({ view: "workspace", workspace: "team-a" })).toBe("#/workspaces/team-a");
    expect(href({ view: "pricing" })).toBe("#/pricing");
    expect(href({ view: "aigateway", tab: "usage", workspace: "team-a" })).toBe(
      "#/aigateway/usage?workspace=team-a",
    );
    expect(href({ view: "users" })).toBe("#/users");
    expect(parseRoute("#/billing?workspace=team-a")).toEqual({
      view: "workspace",
      workspace: "team-a",
    });
  });
});
