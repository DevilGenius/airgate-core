export interface GroupOption {
  id: number;
  name: string;
  platform: string;
}

export interface RoutingGroupList {
  items: GroupOption[];
  error?: string;
}

