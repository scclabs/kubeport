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
  });

  it("parses workspace, metering, users, and settings routes", () => {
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
    expect(parseRoute("#/settings")).toEqual({ view: "settings" });
  });

  it("formats hrefs without any cluster prefix", () => {
    expect(href({ view: "overview" })).toBe("#/");
    expect(href({ view: "overview", workspace: "team a" })).toBe("#/?workspace=team%20a");
    expect(href({ view: "resource", tab: "devboxes" })).toBe("#/devboxes");
    expect(href({ view: "resource", tab: "trainjobs", workspace: "team-a" })).toBe(
      "#/trainjobs?workspace=team-a",
    );
    expect(href({ view: "workspace", workspace: "team-a" })).toBe("#/workspaces/team-a");
    expect(href({ view: "pricing" })).toBe("#/pricing");
    expect(href({ view: "users" })).toBe("#/users");
    expect(parseRoute("#/billing?workspace=team-a")).toEqual({
      view: "workspace",
      workspace: "team-a",
    });
  });
});
