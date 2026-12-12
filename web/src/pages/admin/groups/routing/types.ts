export interface GroupOption {
  id: number;
  name: string;
}

export interface RoutingGroupList {
  items: GroupOption[];
  error?: string;
}

