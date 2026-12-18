/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/
import { IconChevronRight } from "@tabler/icons-react"
import {
  IconActivityHeartbeat,
  IconArrowsTransferDown,
  IconAtom,
  IconBook,
  IconBrain,
  IconChecklist,
  IconCpu,
  IconDeviceMobile,
  IconExternalLink,
  IconHistory,
  IconListDetails,
  IconLogout,
  IconMasksTheater,
  IconMessageCircle,
  IconMessages,
  IconNetwork,
  IconPlugConnected,
  IconPuzzle,
  IconReport,
  IconRobot,
  IconRoute,
  IconServer2,
  IconSettings,
  IconSparkles,
} from "@tabler/icons-react"
import { Link, useRouterState } from "@tanstack/react-router"
import * as React from "react"
import { useTranslation } from "react-i18next"

import { logout } from "@/api/auth"
import { getVersion } from "@/api/system"
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarRail,
} from "@/components/ui/sidebar"
import { useSidebarChannels } from "@/hooks/use-sidebar-channels"
import { teardownChatStore } from "@/lib/agency-chat-controller"
import { LOGIN_PATH } from "@/lib/auth-redirect"
import { useProductNames } from "@/store/product"

interface NavSubItem {
  title: string
  url: string
  translateTitle?: boolean
}

interface NavItem {
  title: string
  url: string
  icon: React.ComponentType<{ className?: string }>
  translateTitle?: boolean
  // When present, the item renders as a nested collapsible whose children are
  // sub-links (e.g. MCP → Config / Servers). `url` is used only to compute the
  // active/expanded state, not as a link.
  children?: NavSubItem[]
}

interface NavGroup {
  label: string
  icon: React.ComponentType<{ className?: string }>
  defaultOpen: boolean
  items: NavItem[]
}

const baseNavGroups: Omit<NavGroup, "items">[] = [
  {
    label: "navigation.model_group",
    icon: IconCpu,
    defaultOpen: false,
  },
  {
    label: "navigation.agent_group",
    icon: IconRobot,
    defaultOpen: false,
  },
  {
    label: "navigation.services",
    icon: IconServer2,
    defaultOpen: false,
  },
]

export function AppSidebar({ ...props }: React.ComponentProps<typeof Sidebar>) {
  const routerState = useRouterState()
  const { t } = useTranslation()
  const currentPath = routerState.location.pathname
  const { channelItems } = useSidebarChannels({ t })

  // Product name and build version, shown in the sidebar footer. Static for
  // the process lifetime, so fetch once; failures leave the name the auth
  // status already supplied.
  const { name } = useProductNames()
  const [version, setVersion] = React.useState("")
  React.useEffect(() => {
    getVersion()
      .then((v) => setVersion(v.version))
      .catch(() => {})
  }, [])

  // Sign out: end the server session, drop the chat socket, and load the
  // login page fresh so no authenticated state lingers in memory.
  const handleLogout = React.useCallback(async () => {
    try {
      await logout()
    } catch {
      // On failure the session may still be live; the login page reports
      // that through /api/auth/status and sends the user back in.
    }
    teardownChatStore()
    window.location.assign(LOGIN_PATH)
  }, [])

  const navGroups: NavGroup[] = React.useMemo(() => {
    return [
      {
        ...baseNavGroups[1],
        items: [
          {
            title: "navigation.agents",
            url: "/agents",
            icon: IconRobot,
            translateTitle: true,
          },
          {
            title: "navigation.bindings",
            url: "/agent/bindings",
            icon: IconArrowsTransferDown,
            translateTitle: true,
          },
          {
            title: "navigation.memory",
            url: "/memory",
            icon: IconBrain,
            translateTitle: true,
          },
          {
            title: "navigation.skills",
            url: "/agent/skills",
            icon: IconSparkles,
            translateTitle: true,
          },
          {
            title: "navigation.cards",
            url: "/agent/cards",
            icon: IconMasksTheater,
            translateTitle: true,
          },
        ],
      },
      {
        ...baseNavGroups[0],
        items: [
          {
            title: "navigation.providers",
            url: "/providers",
            icon: IconRoute,
            translateTitle: true,
          },
          {
            title: "navigation.models",
            url: "/models",
            icon: IconAtom,
            translateTitle: true,
          },
          {
            title: "navigation.task_models",
            url: "/task-models",
            icon: IconChecklist,
            translateTitle: true,
          },
        ],
      },
      {
        label: "navigation.channels_group",
        icon: IconMessages,
        defaultOpen: false,
        items: channelItems
          .map((item) => ({
            title: item.title,
            url: item.url,
            icon: item.icon,
            translateTitle: false,
          }))
          .sort((a, b) => a.title.localeCompare(b.title)),
      },
      {
        ...baseNavGroups[2],
        items: [
          {
            title: "Devices",
            url: "/devices",
            icon: IconDeviceMobile,
            translateTitle: false,
          },
          {
            title: "navigation.network",
            url: "/network",
            icon: IconNetwork,
            translateTitle: true,
          },
          {
            title: "navigation.system",
            url: "/system",
            icon: IconSettings,
            translateTitle: true,
          },
          {
            title: "navigation.modules",
            url: "/modules",
            icon: IconPuzzle,
            translateTitle: true,
          },
          {
            title: "navigation.mcp",
            url: "/mcp",
            icon: IconPlugConnected,
            translateTitle: true,
            children: [
              {
                title: "navigation.mcp_config",
                url: "/mcp/config",
                translateTitle: true,
              },
              {
                title: "navigation.mcp_servers",
                url: "/mcp/servers",
                translateTitle: true,
              },
            ],
          },
          {
            title: "navigation.logs",
            url: "/logs",
            icon: IconListDetails,
            translateTitle: true,
          },
          {
            title: "navigation.audit",
            url: "/audit",
            icon: IconHistory,
            translateTitle: true,
          },
        ],
      },
    ]
  }, [channelItems])

  return (
    <Sidebar
      {...props}
      className="bg-background border-r-border/20 border-r pt-3"
    >
      <SidebarContent className="bg-background">
        {/* Chat is a single page, so it is a direct link rather than a
            disclosure group with one child. */}
        <SidebarMenu className="mb-1 px-2">
          <SidebarMenuItem>
            <SidebarMenuButton
              asChild
              isActive={currentPath === "/"}
              tooltip={t("navigation.chat")}
              className={`h-9 px-3 ${currentPath === "/" ? "bg-accent/80 text-foreground font-medium" : "text-muted-foreground hover:bg-muted/60"}`}
            >
              <Link to="/" data-testid="nav-chat">
                <IconMessageCircle
                  className={`size-4 ${currentPath === "/" ? "opacity-100" : "opacity-60"}`}
                />
                <span>{t("navigation.chat")}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
        {navGroups.map((group) => (
          <Collapsible
            key={group.label}
            defaultOpen={group.defaultOpen}
            className="group/collapsible mb-1"
          >
            <SidebarGroup className="px-2 py-0">
              <SidebarGroupLabel asChild>
                <CollapsibleTrigger className="hover:bg-muted/60 flex w-full cursor-pointer items-center justify-between rounded-md px-2 py-1.5 transition-colors">
                  <span className="flex items-center gap-2 text-sm">
                    <group.icon className="size-4 opacity-60" />
                    {t(group.label)}
                  </span>
                  <IconChevronRight className="size-3.5 opacity-50 transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
                </CollapsibleTrigger>
              </SidebarGroupLabel>
              <CollapsibleContent>
                <SidebarGroupContent className="pt-1">
                  <SidebarMenu>
                    {group.items.map((item) => {
                      const isActive =
                        currentPath === item.url ||
                        (item.url !== "/" &&
                          currentPath.startsWith(`${item.url}/`))

                      // Items with children render as a nested collapsible whose
                      // sub-links are the actual navigation targets. The parent is
                      // a toggle, not a link.
                      if (item.children && item.children.length > 0) {
                        return (
                          <Collapsible
                            key={item.title}
                            defaultOpen={isActive}
                            className="group/sub"
                          >
                            <SidebarMenuItem>
                              <SidebarMenuButton
                                asChild
                                isActive={isActive}
                                className={`h-9 px-3 ${isActive ? "text-foreground font-medium" : "text-muted-foreground hover:bg-muted/60"}`}
                              >
                                <CollapsibleTrigger className="w-full cursor-pointer">
                                  <item.icon
                                    className={`size-4 ${isActive ? "opacity-100" : "opacity-60"}`}
                                  />
                                  <span
                                    className={
                                      isActive ? "opacity-100" : "opacity-80"
                                    }
                                  >
                                    {item.translateTitle === false
                                      ? item.title
                                      : t(item.title)}
                                  </span>
                                  <IconChevronRight className="ml-auto size-3.5 opacity-50 transition-transform duration-200 group-data-[state=open]/sub:rotate-90" />
                                </CollapsibleTrigger>
                              </SidebarMenuButton>
                            </SidebarMenuItem>
                            <CollapsibleContent>
                              <SidebarMenu className="border-border/40 ml-5 border-l pl-1">
                                {item.children.map((child) => {
                                  const childActive = currentPath === child.url
                                  return (
                                    <SidebarMenuItem key={child.title}>
                                      <SidebarMenuButton
                                        asChild
                                        isActive={childActive}
                                        className={`h-8 px-3 text-sm ${childActive ? "bg-accent/80 text-foreground font-medium" : "text-muted-foreground hover:bg-muted/60"}`}
                                      >
                                        <Link to={child.url}>
                                          <span
                                            className={
                                              childActive
                                                ? "opacity-100"
                                                : "opacity-80"
                                            }
                                          >
                                            {child.translateTitle === false
                                              ? child.title
                                              : t(child.title)}
                                          </span>
                                        </Link>
                                      </SidebarMenuButton>
                                    </SidebarMenuItem>
                                  )
                                })}
                              </SidebarMenu>
                            </CollapsibleContent>
                          </Collapsible>
                        )
                      }

                      return (
                        <SidebarMenuItem key={item.title}>
                          <SidebarMenuButton
                            asChild
                            isActive={isActive}
                            className={`h-9 px-3 ${isActive ? "bg-accent/80 text-foreground font-medium" : "text-muted-foreground hover:bg-muted/60"}`}
                          >
                            <Link to={item.url}>
                              <item.icon
                                className={`size-4 ${isActive ? "opacity-100" : "opacity-60"}`}
                              />
                              <span
                                className={
                                  isActive ? "opacity-100" : "opacity-80"
                                }
                              >
                                {item.translateTitle === false
                                  ? item.title
                                  : t(item.title)}
                              </span>
                            </Link>
                          </SidebarMenuButton>
                        </SidebarMenuItem>
                      )
                    })}
                  </SidebarMenu>
                </SidebarGroupContent>
              </CollapsibleContent>
            </SidebarGroup>
          </Collapsible>
        ))}
        {/* Report sits after the groups rather than inside one: it reports on
            the whole install, not on one section of the configuration. */}
        <SidebarMenu className="px-2">
          <SidebarMenuItem>
            <SidebarMenuButton
              asChild
              isActive={currentPath === "/report"}
              tooltip={t("navigation.report")}
              className={`h-9 px-3 ${currentPath === "/report" ? "bg-accent/80 text-foreground font-medium" : "text-muted-foreground hover:bg-muted/60"}`}
            >
              <Link to="/report" data-testid="nav-report">
                <IconReport
                  className={`size-4 ${currentPath === "/report" ? "opacity-100" : "opacity-60"}`}
                />
                <span>{t("navigation.report")}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
          {/* Sign out is the last entry of the menu, styled as its
              neighbours: an action, so a button rather than a link. */}
          <SidebarMenuItem>
            <SidebarMenuButton
              tooltip={t("auth.logout")}
              onClick={() => void handleLogout()}
              data-testid="nav-logout"
              className="text-muted-foreground hover:bg-muted/60 h-9 px-3"
            >
              <IconLogout className="size-4 opacity-60" />
              <span>{t("auth.logout")}</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarContent>
      {/* Status sits below the collapsible groups rather than inside one: it
          describes the running process as a whole, not a section of the
          configuration, and it is what you reach for when something feels
          wrong — so it should not be behind a disclosure. */}
      <SidebarFooter className="gap-0 p-0">
        <SidebarMenu className="px-2 pb-1">
          <SidebarMenuItem>
            <SidebarMenuButton
              asChild
              isActive={currentPath === "/status"}
              tooltip={t("navigation.status")}
            >
              <Link to="/status" data-testid="nav-status">
                <IconActivityHeartbeat className="size-4" />
                <span>{t("navigation.status")}</span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
          {/* The manual is a separate site served by agency, so it opens in a
              new tab and leaves the WebUI where it was. */}
          <SidebarMenuItem>
            <SidebarMenuButton asChild tooltip={t("navigation.manual")}>
              <a
                href="/manual/"
                target="_blank"
                rel="noopener"
                data-testid="nav-manual"
              >
                <IconBook className="size-4" />
                <span>{t("navigation.manual")}</span>
                <IconExternalLink
                  className="ml-auto size-3.5 opacity-50"
                  aria-hidden="true"
                />
              </a>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
        <div
          className="text-muted-foreground px-3 pb-2 text-xs"
          data-testid="nav-product"
        >
          {name}
          {version ? ` v${version}` : ""}
        </div>
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  )
}
